package notification

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/notify"
)

type fakePush struct {
	mu      sync.Mutex
	sent    []notify.PushMessage
	failFor map[string]error
}

func (f *fakePush) Send(_ context.Context, m notify.PushMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.failFor[m.Token]; err != nil {
		return err
	}
	f.sent = append(f.sent, m)
	return nil
}

type fakeMail struct {
	mu   sync.Mutex
	sent []notify.EmailMessage
	err  error
}

func (f *fakeMail) Send(_ context.Context, m notify.EmailMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, m)
	return nil
}

type countingNotifier struct{ n int }

func (c *countingNotifier) Notify(context.Context, notify.Message) error { c.n++; return nil }

type dispEnv struct {
	repo *memRepo
	push *fakePush
	mail *fakeMail
	log  *countingNotifier
	disp *Dispatcher
}

func newDispEnv(t *testing.T) *dispEnv {
	t.Helper()
	m := newMemRepo()
	m.addUser("tA", Recipient{ID: "u-hr", Email: "hr@a.test", Role: "hr"})
	m.addUser("tA", Recipient{ID: "u-admin", Email: "admin@a.test", Role: "tenant_admin"})
	m.addUser("tA", Recipient{ID: "u-eve", EmployeeID: "emp-eve", Email: "eve@a.test", Role: "employee"})
	m.addUser("tA", Recipient{ID: "u-bob", EmployeeID: "emp-bob", Email: "bob@a.test", Role: "manager"})
	m.addUser("tB", Recipient{ID: "u-zed", EmployeeID: "emp-zed", Email: "zed@b.test", Role: "hr"})
	e := &dispEnv{repo: m, push: &fakePush{failFor: map[string]error{}}, mail: &fakeMail{}, log: &countingNotifier{}}
	e.disp = NewDispatcher(DispatcherDeps{Repo: m, Inner: e.log, Push: e.push, Email: e.mail, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).WithClock(func() time.Time { return t0 })
	return e
}

func (e *dispEnv) device(tenant, user, token string) {
	e.repo.devices = append(e.repo.devices, DeviceToken{ID: token, TenantID: tenant, UserID: user, Token: token, Platform: "android"})
}

func (e *dispEnv) notesFor(user string) []Notification {
	var out []Notification
	for _, n := range e.repo.notes {
		if n.UserID == user {
			out = append(out, n)
		}
	}
	return out
}

func TestNotifyResolvesRecipientsAsDocumented(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		msg  notify.Message
		want []string // users with exactly one row
	}{
		{"employee ids", notify.Message{EmployeeIDs: []string{"emp-eve"}}, []string{"u-eve"}},
		{"user ids", notify.Message{UserIDs: []string{"u-bob"}}, []string{"u-bob"}},
		{"roles", notify.Message{Roles: []string{"hr", "tenant_admin"}}, []string{"u-hr", "u-admin"}},
		{"union is de-duplicated", notify.Message{UserIDs: []string{"u-eve"}, EmployeeIDs: []string{"emp-eve", "emp-bob"}, Roles: []string{"manager", "hr"}}, []string{"u-eve", "u-bob", "u-hr"}},
		{"never crosses tenants", notify.Message{EmployeeIDs: []string{"emp-zed"}, UserIDs: []string{"u-zed"}, Roles: []string{"hr"}}, []string{"u-hr"}},
		{"unknown recipients", notify.Message{EmployeeIDs: []string{"nobody"}}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newDispEnv(t)
			tc.msg.TenantID, tc.msg.Type, tc.msg.Title, tc.msg.Body = "tA", notify.TypeLeaveSubmitted, "Leave request", "Eve asked for leave"
			if err := e.disp.Notify(context.Background(), tc.msg); err != nil {
				t.Fatal(err)
			}
			if e.log.n != 1 {
				t.Errorf("the logging notifier must still be called, calls = %d", e.log.n)
			}
			total := 0
			for _, u := range tc.want {
				if n := e.notesFor(u); len(n) != 1 || n[0].TenantID != "tA" || n[0].Title != "Leave request" {
					t.Errorf("user %s rows = %+v", u, n)
				}
				total++
			}
			if len(e.repo.notes) != total {
				t.Errorf("rows = %d, want %d: %+v", len(e.repo.notes), total, e.repo.notes)
			}
		})
	}
}

func TestNotifyDataIsDeepLinkIdsOnlyAndLinkIsNeverStored(t *testing.T) {
	t.Parallel()
	e := newDispEnv(t)
	e.device("tA", "u-eve", "tok-eve-aaaaaaaaaaaaaaa")
	err := e.disp.Notify(context.Background(), notify.Message{TenantID: "tA", Type: notify.TypeLeaveReviewed, EmployeeIDs: []string{"emp-eve"},
		Title: "Leave approved", Body: "Your leave was approved", Link: "https://app/reset?token=SECRET",
		Data: map[string]string{"id": "L1", "employeeId": "emp-eve", "companyCode": "ACME", "token": "SECRET"}})
	if err != nil {
		t.Fatal(err)
	}
	row := e.notesFor("u-eve")[0]
	if strings.Contains(row.Data, "SECRET") || strings.Contains(row.Data, "ACME") || !strings.Contains(row.Data, `"id":"L1"`) {
		t.Errorf("stored data = %s", row.Data)
	}
	if strings.Contains(row.Body, "SECRET") || strings.Contains(row.Title, "SECRET") {
		t.Errorf("row leaks the link: %+v", row)
	}
	if len(e.push.sent) != 1 {
		t.Fatalf("pushes = %d", len(e.push.sent))
	}
	p := e.push.sent[0]
	if p.Data["type"] != notify.TypeLeaveReviewed || p.Data["id"] != "L1" || p.Data["notificationId"] != row.ID || len(p.Data) != 4 {
		t.Errorf("push data = %v", p.Data)
	}
	for _, v := range p.Data {
		if strings.Contains(v, "SECRET") {
			t.Errorf("push leaks a secret: %v", p.Data)
		}
	}
}

func TestInviteAndResetAreEmailOnly(t *testing.T) {
	t.Parallel()
	for _, typ := range []string{notify.TypeInvite, notify.TypePasswordReset} {
		e := newDispEnv(t)
		e.device("tA", "u-eve", "tok-eve-aaaaaaaaaaaaaaa")
		err := e.disp.Notify(context.Background(), notify.Message{TenantID: "tA", Type: typ, UserIDs: []string{"u-eve"}, Email: "eve@a.test",
			Title: "Reset", Body: "Use the link", Link: "https://app/x?token=SECRET", Data: map[string]string{"companyCode": "ACME"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(e.repo.notes) != 0 || len(e.push.sent) != 0 {
			t.Errorf("%s: link types must not be stored or pushed: notes=%d pushes=%d", typ, len(e.repo.notes), len(e.push.sent))
		}
		if len(e.mail.sent) != 1 || e.mail.sent[0].To != "eve@a.test" || !strings.Contains(e.mail.sent[0].Body, "SECRET") {
			t.Errorf("%s: email = %+v", typ, e.mail.sent)
		}
	}
}

func TestEmailAllowList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		typ       string
		wantEmail bool
	}{
		{notify.TypeLeaveReviewed, true},
		{notify.TypeOvertimeReviewed, true},
		{notify.TypeCorrectionReviewed, true},
		{notify.TypeRosterPublished, true},
		{notify.TypeLeaveSubmitted, false},
		{notify.TypeAttendancePending, false},
		{notify.TypeRosterChanged, false},
	}
	for _, tc := range tests {
		e := newDispEnv(t)
		if err := e.disp.Notify(context.Background(), notify.Message{TenantID: "tA", Type: tc.typ, EmployeeIDs: []string{"emp-eve"}, Title: "t", Body: "b"}); err != nil {
			t.Fatal(err)
		}
		if got := len(e.mail.sent) == 1 && e.mail.sent[0].To == "eve@a.test"; got != tc.wantEmail {
			t.Errorf("%s: emailed = %v, want %v (%+v)", tc.typ, got, tc.wantEmail, e.mail.sent)
		}
		if len(e.repo.notes) != 1 {
			t.Errorf("%s: in-app row missing", tc.typ)
		}
	}
}

func TestDeliveryFailuresNeverFailTheRequest(t *testing.T) {
	t.Parallel()
	e := newDispEnv(t)
	e.device("tA", "u-eve", "tok-good-aaaaaaaaaaaaaaa")
	e.device("tA", "u-eve", "tok-flaky-aaaaaaaaaaaaaa")
	e.push.failFor["tok-flaky-aaaaaaaaaaaaaa"] = errors.New("fcm down")
	e.mail.err = errors.New("smtp down")
	err := e.disp.Notify(context.Background(), notify.Message{TenantID: "tA", Type: notify.TypeLeaveReviewed, EmployeeIDs: []string{"emp-eve"}, Title: "t", Body: "b"})
	if err != nil {
		t.Fatalf("Notify must not fail: %v", err)
	}
	if len(e.push.sent) != 1 || len(e.repo.notes) != 1 {
		t.Fatalf("other deliveries must continue: pushes=%d notes=%d", len(e.push.sent), len(e.repo.notes))
	}
	for _, d := range e.repo.devices {
		if d.DeletedAt != nil {
			t.Errorf("a transient failure must not deactivate %s", d.Token)
		}
	}
}

func TestInvalidPushTokenIsDeactivated(t *testing.T) {
	t.Parallel()
	e := newDispEnv(t)
	e.device("tA", "u-eve", "tok-dead-aaaaaaaaaaaaaaa")
	e.device("tA", "u-eve", "tok-live-aaaaaaaaaaaaaaa")
	e.push.failFor["tok-dead-aaaaaaaaaaaaaaa"] = notify.ErrInvalidToken
	if err := e.disp.Notify(context.Background(), notify.Message{TenantID: "tA", Type: notify.TypeLeaveSubmitted, EmployeeIDs: []string{"emp-eve"}, Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	for _, d := range e.repo.devices {
		if dead := d.Token == "tok-dead-aaaaaaaaaaaaaaa"; (d.DeletedAt != nil) != dead {
			t.Errorf("token %s deactivated = %v", d.Token, d.DeletedAt != nil)
		}
	}
	// The next message no longer targets the dead token.
	e.push.failFor = map[string]error{}
	_ = e.disp.Notify(context.Background(), notify.Message{TenantID: "tA", Type: notify.TypeLeaveSubmitted, EmployeeIDs: []string{"emp-eve"}, Title: "t", Body: "b"})
	for _, p := range e.push.sent {
		if p.Token == "tok-dead-aaaaaaaaaaaaaaa" {
			t.Error("dead token was used again")
		}
	}
}

func TestPushOnlyReachesRecipientsOfTheTenant(t *testing.T) {
	t.Parallel()
	e := newDispEnv(t)
	e.device("tA", "u-eve", "tok-eve-aaaaaaaaaaaaaaa")
	e.device("tB", "u-zed", "tok-zed-aaaaaaaaaaaaaaa")
	e.device("tB", "u-eve", "tok-foreign-aaaaaaaaaaaaa") // same user id string, other tenant
	_ = e.disp.Notify(context.Background(), notify.Message{TenantID: "tA", Type: notify.TypeLeaveSubmitted, Roles: []string{"hr", "employee"}, Title: "t", Body: "b"})
	for _, p := range e.push.sent {
		if p.Token != "tok-eve-aaaaaaaaaaaaaaa" {
			t.Errorf("push to a token outside the tenant/recipients: %s", p.Token)
		}
	}
	if len(e.push.sent) != 1 {
		t.Errorf("pushes = %d", len(e.push.sent))
	}
}

func TestNotifyWithoutProvidersOrTenant(t *testing.T) {
	t.Parallel()
	m := newMemRepo()
	m.addUser("tA", Recipient{ID: "u-eve", EmployeeID: "emp-eve", Role: "employee"})
	d := NewDispatcher(DispatcherDeps{Repo: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err := d.Notify(context.Background(), notify.Message{TenantID: "tA", Type: notify.TypeLeaveReviewed, EmployeeIDs: []string{"emp-eve"}, Title: "t"}); err != nil || len(m.notes) != 1 {
		t.Fatalf("in-app only: %v notes=%d", err, len(m.notes))
	}
	if err := d.Notify(context.Background(), notify.Message{Type: notify.TypeLeaveReviewed, EmployeeIDs: []string{"emp-eve"}}); err != nil || len(m.notes) != 1 {
		t.Fatalf("a message without tenant must be dropped: %v notes=%d", err, len(m.notes))
	}
}
