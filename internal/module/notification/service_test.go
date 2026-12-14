package notification

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// memRepo is an in-memory Repository that, like the real one, scopes everything to the tenant in
// ctx and every notification / token read to the owning user.
type memRepo struct {
	mu      sync.Mutex
	notes   []Notification
	devices []DeviceToken
	users   []Recipient // all active users, with tenant in tenants[user id]
	tenants map[string]string
}

func newMemRepo() *memRepo { return &memRepo{tenants: map[string]string{}} }

func (m *memRepo) tid(ctx context.Context) (string, error) { return tenancy.TenantID(ctx) }

func (m *memRepo) addUser(tenant string, u Recipient) {
	m.users = append(m.users, u)
	m.tenants[u.ID] = tenant
}

func (m *memRepo) CreateNotifications(ctx context.Context, rows []Notification) error {
	t, err := m.tid(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rows {
		r.TenantID = t
		m.notes = append(m.notes, r)
	}
	return nil
}

func (m *memRepo) ListNotifications(ctx context.Context, p ListParams) ([]Notification, int64, error) {
	t, err := m.tid(ctx)
	if err != nil {
		return nil, 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Notification
	for _, n := range m.notes {
		if n.TenantID == t && n.UserID == p.UserID && (!p.UnreadOnly || n.ReadAt == nil) {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	total := int64(len(out))
	if p.Offset >= len(out) {
		return nil, total, nil
	}
	out = out[p.Offset:]
	if p.Limit > 0 && len(out) > p.Limit {
		out = out[:p.Limit]
	}
	return out, total, nil
}

func (m *memRepo) CountUnread(ctx context.Context, userID string) (int64, error) {
	_, total, err := m.ListNotifications(ctx, ListParams{UserID: userID, UnreadOnly: true})
	return total, err
}

func (m *memRepo) GetNotification(ctx context.Context, userID, id string) (Notification, error) {
	t, err := m.tid(ctx)
	if err != nil {
		return Notification{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.notes {
		if n.ID == id && n.TenantID == t && n.UserID == userID {
			return n, nil
		}
	}
	return Notification{}, database.ErrNotFound
}

func (m *memRepo) MarkRead(ctx context.Context, userID, id string, at time.Time) error {
	t, err := m.tid(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, n := range m.notes {
		if n.ID == id && n.TenantID == t && n.UserID == userID && n.ReadAt == nil {
			m.notes[i].ReadAt = &at
		}
	}
	return nil
}

func (m *memRepo) MarkAllRead(ctx context.Context, userID string, at time.Time) (int64, error) {
	t, err := m.tid(ctx)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var c int64
	for i, n := range m.notes {
		if n.TenantID == t && n.UserID == userID && n.ReadAt == nil {
			m.notes[i].ReadAt = &at
			c++
		}
	}
	return c, nil
}

func (m *memRepo) live(t string) []int {
	var idx []int
	for i, d := range m.devices {
		if d.TenantID == t && d.DeletedAt == nil {
			idx = append(idx, i)
		}
	}
	return idx
}

func (m *memRepo) DeviceByToken(ctx context.Context, token string) (DeviceToken, error) {
	t, err := m.tid(ctx)
	if err != nil {
		return DeviceToken{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, i := range m.live(t) {
		if m.devices[i].Token == token {
			return m.devices[i], nil
		}
	}
	return DeviceToken{}, database.ErrNotFound
}

func (m *memRepo) CreateDevice(ctx context.Context, d DeviceToken) error {
	t, err := m.tid(ctx)
	if err != nil {
		return err
	}
	d.TenantID = t
	m.mu.Lock()
	m.devices = append(m.devices, d)
	m.mu.Unlock()
	return nil
}

func (m *memRepo) UpdateDevice(ctx context.Context, d DeviceToken) error {
	t, err := m.tid(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, i := range m.live(t) {
		if m.devices[i].ID == d.ID {
			d.TenantID = t
			m.devices[i] = d
			return nil
		}
	}
	return database.ErrNotFound
}

func (m *memRepo) DeactivateTokenElsewhere(ctx context.Context, token string, at time.Time) error {
	t, err := m.tid(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, d := range m.devices {
		if d.Token == token && d.TenantID != t && d.DeletedAt == nil {
			m.devices[i].DeletedAt = &at
		}
	}
	return nil
}

func (m *memRepo) DeactivateUserToken(ctx context.Context, userID, token string, at time.Time) (int64, error) {
	t, err := m.tid(ctx)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var c int64
	for _, i := range m.live(t) {
		if m.devices[i].UserID == userID && m.devices[i].Token == token {
			m.devices[i].DeletedAt = &at
			c++
		}
	}
	return c, nil
}

func (m *memRepo) DeactivateToken(ctx context.Context, token string, at time.Time) error {
	t, err := m.tid(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, i := range m.live(t) {
		if m.devices[i].Token == token {
			m.devices[i].DeletedAt = &at
		}
	}
	return nil
}

func (m *memRepo) ActiveTokens(ctx context.Context, userIDs []string) ([]DeviceToken, error) {
	t, err := m.tid(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DeviceToken
	for _, i := range m.live(t) {
		if slices.Contains(userIDs, m.devices[i].UserID) {
			out = append(out, m.devices[i])
		}
	}
	return out, nil
}

func (m *memRepo) pick(ctx context.Context, match func(Recipient) bool) ([]Recipient, error) {
	t, err := m.tid(ctx)
	if err != nil {
		return nil, err
	}
	var out []Recipient
	for _, u := range m.users {
		if m.tenants[u.ID] == t && match(u) {
			out = append(out, u)
		}
	}
	return out, nil
}

func (m *memRepo) UsersByIDs(ctx context.Context, ids []string) ([]Recipient, error) {
	return m.pick(ctx, func(u Recipient) bool { return slices.Contains(ids, u.ID) })
}

func (m *memRepo) UsersByEmployeeIDs(ctx context.Context, ids []string) ([]Recipient, error) {
	return m.pick(ctx, func(u Recipient) bool { return u.EmployeeID != "" && slices.Contains(ids, u.EmployeeID) })
}

func (m *memRepo) UsersByRoles(ctx context.Context, roles []string) ([]Recipient, error) {
	return m.pick(ctx, func(u Recipient) bool { return slices.Contains(roles, u.Role) })
}

// ---- helpers ----

func as(tenant, user, emp string) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: user, TenantID: tenant, Role: tenancy.RoleEmployee, EmployeeID: emp})
}

func status(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

var t0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func seed(m *memRepo, tenant, user, title string, at time.Time, read bool) string {
	n := Notification{ID: tenant + "-" + user + "-" + title, TenantID: tenant, UserID: user, Type: "leave.reviewed", Title: title, Data: `{"id":"L1"}`, CreatedAt: at}
	if read {
		n.ReadAt = &at
	}
	m.notes = append(m.notes, n)
	return n.ID
}

func TestListNewestFirstUnreadOnlyAndOwnership(t *testing.T) {
	t.Parallel()
	m := newMemRepo()
	seed(m, "tA", "alice", "old", t0, true)
	seed(m, "tA", "alice", "mid", t0.Add(time.Hour), false)
	seed(m, "tA", "alice", "new", t0.Add(2*time.Hour), false)
	seed(m, "tA", "bob", "bobs", t0.Add(3*time.Hour), false)
	seed(m, "tB", "alice", "other tenant same user id", t0.Add(4*time.Hour), false)
	svc := NewService(m)

	tests := []struct {
		name string
		ctx  context.Context
		in   ListNotificationsInput
		want []string
		more int64
	}{
		{"alice newest first", as("tA", "alice", ""), ListNotificationsInput{}, []string{"new", "mid", "old"}, 3},
		{"alice unread only", as("tA", "alice", ""), ListNotificationsInput{UnreadOnly: true}, []string{"new", "mid"}, 2},
		{"bob sees only his", as("tA", "bob", ""), ListNotificationsInput{}, []string{"bobs"}, 1},
		{"tenant B sees only its own row", as("tB", "alice", ""), ListNotificationsInput{}, []string{"other tenant same user id"}, 1},
		{"nobody", as("tA", "carol", ""), ListNotificationsInput{}, nil, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := svc.List(tc.ctx, tc.in)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, n := range out.Items {
				got = append(got, n.Title)
			}
			if !slices.Equal(got, tc.want) || out.Pagination.TotalItems != tc.more {
				t.Fatalf("titles = %v total %d, want %v total %d", got, out.Pagination.TotalItems, tc.want, tc.more)
			}
			if out.Items == nil {
				t.Fatal("items must never be nil")
			}
		})
	}
	p2, err := svc.List(as("tA", "alice", ""), ListNotificationsInput{})
	if err != nil || p2.Items[0].Data["id"] != "L1" || p2.Pagination.PageSize != 20 {
		t.Fatalf("data/pagination defaults: %+v %v", p2, err)
	}
	if _, err := svc.List(context.Background(), ListNotificationsInput{}); status(err) != http.StatusUnauthorized {
		t.Fatalf("no principal = %v", err)
	}
}

func TestMarkReadIsOwnedIdempotentAndTenantScoped(t *testing.T) {
	t.Parallel()
	m := newMemRepo()
	aliceID := seed(m, "tA", "alice", "a", t0, false)
	bobID := seed(m, "tA", "bob", "b", t0, false)
	otherTenant := seed(m, "tB", "alice", "x", t0, false)
	svc := NewService(m).WithClock(func() time.Time { return t0.Add(time.Hour) })
	ctx := as("tA", "alice", "")

	// Alice cannot read or mark Bob's notification, nor one of another tenant: 404, and it stays unread.
	for _, id := range []string{bobID, otherTenant, "missing"} {
		if _, err := svc.MarkRead(ctx, id); status(err) != http.StatusNotFound {
			t.Fatalf("MarkRead(%s) = %v, want 404", id, err)
		}
	}
	for _, n := range m.notes {
		if n.ID != aliceID && n.ReadAt != nil {
			t.Fatalf("someone else's notification %s was marked read", n.ID)
		}
	}
	out, err := svc.MarkRead(ctx, aliceID)
	if err != nil || out.ReadAt == nil || !out.ReadAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("MarkRead = %+v %v", out, err)
	}
	again, err := NewService(m).WithClock(func() time.Time { return t0.Add(5 * time.Hour) }).MarkRead(ctx, aliceID)
	if err != nil || !again.ReadAt.Equal(*out.ReadAt) {
		t.Fatalf("second MarkRead must keep the first read time: %+v %v", again, err)
	}
}

func TestUnreadCountAndReadAll(t *testing.T) {
	t.Parallel()
	m := newMemRepo()
	seed(m, "tA", "alice", "1", t0, false)
	seed(m, "tA", "alice", "2", t0, false)
	seed(m, "tA", "alice", "3", t0, true)
	seed(m, "tA", "bob", "b", t0, false)
	seed(m, "tB", "alice", "x", t0, false)
	svc := NewService(m)
	ctx := as("tA", "alice", "")

	if c, err := svc.UnreadCount(ctx); err != nil || c.Count != 2 {
		t.Fatalf("unread = %+v %v", c, err)
	}
	if r, err := svc.MarkAllRead(ctx); err != nil || r.Updated != 2 {
		t.Fatalf("read-all = %+v %v", r, err)
	}
	if c, _ := svc.UnreadCount(ctx); c.Count != 0 {
		t.Fatalf("unread after read-all = %d", c.Count)
	}
	if c, _ := svc.UnreadCount(as("tA", "bob", "")); c.Count != 1 {
		t.Fatalf("read-all touched bob: %d", c.Count)
	}
	if c, _ := svc.UnreadCount(as("tB", "alice", "")); c.Count != 1 {
		t.Fatalf("read-all touched another tenant: %d", c.Count)
	}
	if r, _ := svc.MarkAllRead(ctx); r.Updated != 0 {
		t.Fatalf("second read-all updated %d", r.Updated)
	}
}

func TestDeviceRegistration(t *testing.T) {
	t.Parallel()
	const tok = "fcm-token-aaaaaaaaaaaa"
	m := newMemRepo()
	now := t0
	svc := NewService(m).WithClock(func() time.Time { return now })
	alice, bob := as("tA", "alice", "e1"), as("tA", "bob", "e2")

	d1, err := svc.RegisterDevice(alice, RegisterDeviceInput{Token: tok, Platform: PlatformAndroid, AppVersion: "1.0"})
	if err != nil || d1.ID == "" || d1.Platform != "android" {
		t.Fatalf("register = %+v %v", d1, err)
	}
	// Refresh: same token -> same row, newer last seen, no duplicate.
	now = t0.Add(time.Hour)
	d2, err := svc.RegisterDevice(alice, RegisterDeviceInput{Token: tok, Platform: PlatformAndroid, AppVersion: "1.1"})
	if err != nil || d2.ID != d1.ID || !d2.LastSeenAt.Equal(now) || d2.AppVersion != "1.1" || len(m.devices) != 1 {
		t.Fatalf("refresh = %+v %v rows=%d", d2, err, len(m.devices))
	}
	// Another account on the same device takes the token over.
	if _, err := svc.RegisterDevice(bob, RegisterDeviceInput{Token: tok, Platform: PlatformAndroid}); err != nil {
		t.Fatal(err)
	}
	if len(m.devices) != 1 || m.devices[0].UserID != "bob" || m.devices[0].EmployeeID != "e2" {
		t.Fatalf("token must move to bob: %+v", m.devices)
	}
	// Alice cannot unregister bob's token.
	if r, err := svc.UnregisterDevice(alice, UnregisterDeviceInput{Token: tok}); err != nil || r.Unregistered || m.devices[0].DeletedAt != nil {
		t.Fatalf("alice unregistering bob's token: %+v %v", r, err)
	}
	if r, err := svc.UnregisterDevice(bob, UnregisterDeviceInput{Token: tok}); err != nil || !r.Unregistered || m.devices[0].DeletedAt == nil {
		t.Fatalf("unregister = %+v %v", r, err)
	}
	if r, err := svc.UnregisterDevice(bob, UnregisterDeviceInput{Token: tok}); err != nil || r.Unregistered {
		t.Fatalf("second unregister must be a no-op: %+v %v", r, err)
	}
	// Re-register after unregister makes a fresh active row.
	if _, err := svc.RegisterDevice(bob, RegisterDeviceInput{Token: tok, Platform: PlatformIOS}); err != nil || len(m.devices) != 2 || m.devices[1].DeletedAt != nil {
		t.Fatalf("re-register: %+v %v", m.devices, err)
	}
}

func TestDeviceTokenIsolationAcrossTenants(t *testing.T) {
	t.Parallel()
	const tok = "fcm-token-bbbbbbbbbbbb"
	m := newMemRepo()
	svc := NewService(m).WithClock(func() time.Time { return t0 })
	if _, err := svc.RegisterDevice(as("tA", "alice", "e1"), RegisterDeviceInput{Token: tok, Platform: PlatformIOS}); err != nil {
		t.Fatal(err)
	}
	// The same install signs in to company B: tenant A's registration is deactivated.
	if _, err := svc.RegisterDevice(as("tB", "zed", "e9"), RegisterDeviceInput{Token: tok, Platform: PlatformIOS}); err != nil {
		t.Fatal(err)
	}
	a, _ := m.ActiveTokens(tenancy.WithTenant(context.Background(), "tA"), []string{"alice"})
	b, _ := m.ActiveTokens(tenancy.WithTenant(context.Background(), "tB"), []string{"zed"})
	if len(a) != 0 || len(b) != 1 {
		t.Fatalf("tenant A tokens = %d (want 0), tenant B = %d (want 1)", len(a), len(b))
	}
	// Tenant B's user id lookups never see tenant A's rows even with the same user id.
	if got, _ := m.ActiveTokens(tenancy.WithTenant(context.Background(), "tB"), []string{"alice"}); len(got) != 0 {
		t.Fatalf("cross-tenant token leak: %v", got)
	}
}
