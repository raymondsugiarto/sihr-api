package notification

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/reqmeta"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// deliveryTimeout bounds all work of one Notify call (database, FCM, SMTP).
const deliveryTimeout = 20 * time.Second

// fanOut is how many push / email sends run at once inside one Notify call.
const fanOut = 8

// linkTypes are delivered by email only: their Link carries a one-time token, so they are never
// stored in the in-app center or pushed.
var linkTypes = []string{notify.TypeInvite, notify.TypePasswordReset}

// emailTypes is the allow-list of event types also emailed to users who have an email address
// (outcomes the employee should not miss). Everything else stays in-app and push.
var emailTypes = []string{
	notify.TypeLeaveReviewed, notify.TypeOvertimeReviewed, notify.TypeCorrectionReviewed, notify.TypeRosterPublished, notify.TypePayslipAvailable,
}

// dataKeys is the allow-list of Message.Data keys stored and pushed: deep-link ids only.
var dataKeys = []string{"id", "employeeId"}

// DispatcherDeps groups the collaborators of the Dispatcher. Push and Email may be nil (provider off).
type DispatcherDeps struct {
	Repo  Repository
	Inner notify.Notifier // the logging notifier; every message is passed to it first
	Push  notify.PushSender
	Email notify.EmailSender
	Log   *slog.Logger
}

// Dispatcher is the notify.Notifier of the application: it logs the message, stores one in-app
// notification per resolved recipient, pushes to the recipients' active devices and emails the
// allow-listed types. Notify never returns an error and never fails the caller: problems are
// logged and delivery continues.
//
// It works on its own context (tenant bound, request cancellation and the caller's transaction
// left out), so a delivery failure cannot poison the business transaction it was called from.
type Dispatcher struct {
	repo  Repository
	inner notify.Notifier
	push  notify.PushSender
	email notify.EmailSender
	log   *slog.Logger
	now   func() time.Time
}

// NewDispatcher builds the dispatcher.
func NewDispatcher(d DispatcherDeps) *Dispatcher {
	inner := d.Inner
	if inner == nil {
		inner = notify.Noop{}
	}
	return &Dispatcher{repo: d.Repo, inner: inner, push: d.Push, email: d.Email, log: d.Log, now: time.Now}
}

// WithClock overrides the clock (tests).
func (d *Dispatcher) WithClock(now func() time.Time) *Dispatcher { d.now = now; return d }

// Notify implements notify.Notifier.
func (d *Dispatcher) Notify(ctx context.Context, m notify.Message) error {
	_ = d.inner.Notify(ctx, m)
	if m.TenantID == "" {
		return nil
	}
	requestID := reqmeta.From(ctx).RequestID
	dctx, cancel := context.WithTimeout(tenancy.WithTenant(context.Background(), m.TenantID), deliveryTimeout)
	defer cancel()
	logErr := func(stage string, err error) {
		d.log.WarnContext(dctx, "notification delivery failed", "stage", stage, "type", m.Type, "tenant_id", m.TenantID, "request_id", requestID, "error", err)
	}

	// Direct email (invite, reset): the only place Message.Link is used.
	if m.Email != "" && d.email != nil {
		body := m.Body
		if m.Link != "" {
			body += "\n\n" + m.Link
		}
		if err := d.email.Send(dctx, notify.EmailMessage{To: m.Email, Subject: m.Title, Body: body}); err != nil {
			logErr("email", err)
		}
	}
	if slices.Contains(linkTypes, m.Type) {
		return nil
	}

	users, err := d.resolve(dctx, m)
	if err != nil {
		logErr("resolve", err)
		return nil
	}
	if len(users) == 0 {
		return nil
	}

	data := filterData(m.Data)
	dataJSON, _ := json.Marshal(data)
	now := d.now().UTC()
	rows := make([]Notification, 0, len(users))
	idOf := make(map[string]string, len(users)) // user id -> notification id
	for _, u := range users {
		id := uuid.NewString()
		idOf[u.ID] = id
		rows = append(rows, Notification{ID: id, UserID: u.ID, Type: m.Type, Title: m.Title, Body: m.Body, Data: string(dataJSON), CreatedAt: now, UpdatedAt: now})
	}
	if err := d.repo.CreateNotifications(dctx, rows); err != nil {
		logErr("store", err)
		// Continue: push and email do not depend on the stored row (the push just lacks notificationId).
		idOf = map[string]string{}
	}

	d.pushAll(dctx, m, data, users, idOf, logErr)
	if d.email != nil && slices.Contains(emailTypes, m.Type) {
		d.emailAll(dctx, m, users, logErr)
	}
	return nil
}

// resolve returns the distinct active users the message addresses (users, employees, roles).
func (d *Dispatcher) resolve(ctx context.Context, m notify.Message) ([]Recipient, error) {
	var all []Recipient
	if len(m.UserIDs) > 0 {
		r, err := d.repo.UsersByIDs(ctx, m.UserIDs)
		if err != nil {
			return nil, err
		}
		all = append(all, r...)
	}
	if len(m.EmployeeIDs) > 0 {
		r, err := d.repo.UsersByEmployeeIDs(ctx, m.EmployeeIDs)
		if err != nil {
			return nil, err
		}
		all = append(all, r...)
	}
	if len(m.Roles) > 0 {
		r, err := d.repo.UsersByRoles(ctx, m.Roles)
		if err != nil {
			return nil, err
		}
		all = append(all, r...)
	}
	seen := make(map[string]bool, len(all))
	out := all[:0]
	for _, u := range all {
		if !seen[u.ID] {
			seen[u.ID] = true
			out = append(out, u)
		}
	}
	return out, nil
}

func (d *Dispatcher) pushAll(ctx context.Context, m notify.Message, data map[string]string, users []Recipient, idOf map[string]string, logErr func(string, error)) {
	if d.push == nil {
		return
	}
	ids := make([]string, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	tokens, err := d.repo.ActiveTokens(ctx, ids)
	if err != nil {
		logErr("tokens", err)
		return
	}
	each(tokens, func(t DeviceToken) {
		payload := map[string]string{"type": m.Type}
		for k, v := range data {
			payload[k] = v
		}
		if id := idOf[t.UserID]; id != "" {
			payload["notificationId"] = id
		}
		err := d.push.Send(ctx, notify.PushMessage{Token: t.Token, Title: m.Title, Body: m.Body, Data: payload})
		switch {
		case err == nil:
		case errors.Is(err, notify.ErrInvalidToken):
			if derr := d.repo.DeactivateToken(ctx, t.Token, d.now().UTC()); derr != nil {
				logErr("deactivate_token", derr)
			}
		default:
			logErr("push", err)
		}
	})
}

func (d *Dispatcher) emailAll(ctx context.Context, m notify.Message, users []Recipient, logErr func(string, error)) {
	var to []string
	for _, u := range users {
		e := strings.TrimSpace(u.Email)
		if e != "" && !strings.EqualFold(e, m.Email) {
			to = append(to, e)
		}
	}
	each(to, func(addr string) {
		if err := d.email.Send(ctx, notify.EmailMessage{To: addr, Subject: m.Title, Body: m.Body}); err != nil {
			logErr("email", err)
		}
	})
}

// filterData keeps only the allow-listed deep-link keys.
func filterData(in map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range dataKeys {
		if v, ok := in[k]; ok && v != "" {
			out[k] = v
		}
	}
	return out
}

// each runs fn over items with at most fanOut concurrent calls and returns when all are done.
func each[T any](items []T, fn func(T)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, fanOut)
	for _, it := range items {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			fn(it)
		}()
	}
	wg.Wait()
}
