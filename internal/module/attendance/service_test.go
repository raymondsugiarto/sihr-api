package attendance

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/geo"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type memRepo struct {
	Repository
	events map[string]Event
}

func (m *memRepo) LockEmployee(context.Context, string) error { return nil }
func (m *memRepo) CreateEvent(_ context.Context, e Event) error {
	m.events[e.ID] = e
	return nil
}
func (m *memRepo) UpdateEvent(_ context.Context, e Event) error { m.events[e.ID] = e; return nil }
func (m *memRepo) GetEvent(_ context.Context, id string) (Event, error) {
	e, ok := m.events[id]
	if !ok {
		return Event{}, database.ErrNotFound
	}
	return e, nil
}
func (m *memRepo) EventsOn(_ context.Context, emp string, d civil.Date) ([]Event, error) {
	var out []Event
	for _, e := range m.events {
		if e.EmployeeID == emp && e.WorkDate == d && e.Status != StatusRejected {
			out = append(out, e)
		}
	}
	return out, nil
}
func (m *memRepo) LastClockIn(_ context.Context, emp string, since time.Time) (Event, error) {
	var all []Event
	for _, e := range m.events {
		if e.EmployeeID == emp && e.EventType == TypeClockIn && e.Status != StatusRejected && !e.OccurredAt.Before(since) {
			all = append(all, e)
		}
	}
	if len(all) == 0 {
		return Event{}, database.ErrNotFound
	}
	sort.Slice(all, func(i, j int) bool { return all[i].OccurredAt.After(all[j].OccurredAt) })
	return all[0], nil
}

type fakeEmployees struct{ m map[string]employee.Brief }

func (f fakeEmployees) Brief(_ context.Context, id string) (employee.Brief, error) {
	b, ok := f.m[id]
	if !ok {
		return employee.Brief{}, database.ErrNotFound
	}
	return b, nil
}

// Briefs honours the id and manager filters like the real service (department is not modelled).
func (f fakeEmployees) Briefs(_ context.Context, ids []string, _ string, managerID string) ([]employee.Brief, error) {
	var out []employee.Brief
	for _, b := range f.m {
		if len(ids) > 0 && !slices.Contains(ids, b.ID) {
			continue
		}
		if managerID != "" && b.ManagerID != managerID {
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

type fakeLocations struct{}

func (fakeLocations) Fences(_ context.Context, ids []string) ([]geo.Fence, map[string]organization.WorkLocation, error) {
	locs := map[string]organization.WorkLocation{}
	var fences []geo.Fence
	for _, id := range ids {
		if id == "hq" {
			locs[id] = organization.WorkLocation{ID: "hq", Code: "HQ", Name: "HQ", Latitude: -6.2, Longitude: 106.8, RadiusMeters: 100, IsActive: true}
			fences = append(fences, geo.Fence{ID: "hq", Center: geo.Point{Lat: -6.2, Lng: 106.8}, RadiusMeters: 100})
		}
	}
	return fences, locs, nil
}

type noSchedule struct{}

func (noSchedule) Schedule(context.Context, []string, civil.Date, civil.Date, *time.Location) (map[string]map[civil.Date]roster.Day, map[civil.Date]string, error) {
	return map[string]map[civil.Date]roster.Day{}, map[civil.Date]string{}, nil
}

// noLeave is a LeaveChecker with nobody on leave.
type noLeave struct{}

func (noLeave) OnLeave(context.Context, []string, civil.Date, civil.Date) (map[string]map[civil.Date]bool, error) {
	return map[string]map[civil.Date]bool{}, nil
}

type fixedSettings struct{ s tenant.Setting }

func (f fixedSettings) Settings(context.Context) (tenant.Setting, error) { return f.s, nil }

type okDevices struct{}

func (okDevices) CheckDevice(context.Context, string, string) error { return nil }

type noAudit struct{}

func (noAudit) Record(context.Context, string, string, string, any) error { return nil }

type txNoop struct{}

func (txNoop) InTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

func newSvc(now time.Time) (*Service, *memRepo) {
	repo := &memRepo{events: map[string]Event{}}
	set := tenant.DefaultSetting("Asia/Jakarta", "en")
	svc := NewService(Deps{
		Repo: repo, Tx: txNoop{}, Locations: fakeLocations{}, Schedule: noSchedule{}, Settings: fixedSettings{set},
		Devices: okDevices{}, Leave: noLeave{}, Notifier: notify.Noop{}, Audit: noAudit{}, OfflineMaxAge: 72 * time.Hour,
		Employees: fakeEmployees{m: map[string]employee.Brief{
			"emp":  {ID: "emp", FullName: "Eve", Status: employee.StatusActive, ManagerID: "boss", WorkLocationIDs: []string{"hq"}},
			"boss": {ID: "boss", FullName: "Bob", Status: employee.StatusActive, WorkLocationIDs: []string{"hq"}},
			"peer": {ID: "peer", FullName: "Pat", Status: employee.StatusActive, ManagerID: "other", WorkLocationIDs: []string{"hq"}},
		}},
	}).WithClock(func() time.Time { return now })
	return svc, repo
}

func as(empID string, role tenancy.Role) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + empID, TenantID: "t1", Role: role, EmployeeID: empID})
}

func f64(v float64) *float64 { return &v }

func httpStatus(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func TestClockInOutFlow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC) // 08:00 Jakarta
	svc, _ := newSvc(now)
	ctx := as("emp", tenancy.RoleEmployee)

	in := ClockInput{Latitude: f64(-6.2002), Longitude: f64(106.8), AccuracyMeters: 15, ClientTime: ptrTime(now.Add(-time.Hour))}
	out, err := svc.ClockIn(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusApproved || !out.AutoApproved || !out.InRange || out.WorkDate.String() != "2026-11-30" || !out.OccurredAt.Equal(now) {
		t.Fatalf("in-range clock-in = %+v", out)
	}
	if _, err := svc.ClockIn(ctx, in); httpStatus(err) != http.StatusConflict {
		t.Fatalf("second clock-in must conflict, got %v", err)
	}
	// Out of range without a reason -> 422 asking for one; with a reason -> pending.
	far := ClockInput{Latitude: f64(-6.25), Longitude: f64(106.8), AccuracyMeters: 15}
	if _, err := svc.ClockOut(ctx, far); httpStatus(err) != http.StatusUnprocessableEntity {
		t.Fatalf("missing reason must be 422, got %v", err)
	}
	far.Reason = "client visit"
	o2, err := svc.ClockOut(ctx, far)
	if err != nil {
		t.Fatal(err)
	}
	if o2.Status != StatusPending || o2.InRange || o2.Flags[0] != FlagOutOfRange || o2.WorkDate.String() != "2026-11-30" {
		t.Fatalf("out-of-range clock-out = %+v", o2)
	}
}

func TestClockOutNeedsClockIn(t *testing.T) {
	t.Parallel()
	svc, _ := newSvc(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
	_, err := svc.ClockOut(as("emp", tenancy.RoleEmployee), ClockInput{Latitude: f64(-6.2), Longitude: f64(106.8), AccuracyMeters: 5})
	if httpStatus(err) != http.StatusConflict {
		t.Fatalf("want 409, got %v", err)
	}
}

func TestOfflineEventKeepsBothTimes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	svc, _ := newSvc(now)
	ctx := as("emp", tenancy.RoleEmployee)
	clientAt := now.Add(-2 * time.Hour)
	out, err := svc.ClockIn(ctx, ClockInput{Latitude: f64(-6.2), Longitude: f64(106.8), AccuracyMeters: 5, Offline: true, ClientTime: &clientAt, Reason: "no signal"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.OccurredAt.Equal(clientAt) || !out.ServerReceivedAt.Equal(now) || out.Status != StatusPending || !out.IsOffline {
		t.Fatalf("offline event = %+v", out)
	}
	old := now.Add(-73 * time.Hour)
	if _, err := svc.ClockIn(as("boss", tenancy.RoleManager), ClockInput{Latitude: f64(-6.2), Longitude: f64(106.8), AccuracyMeters: 5, Offline: true, ClientTime: &old, Reason: "x"}); httpStatus(err) != http.StatusUnprocessableEntity {
		t.Fatalf("too-old offline event must be refused, got %v", err)
	}
	future := now.Add(10 * time.Minute)
	if _, err := svc.ClockIn(as("boss", tenancy.RoleManager), ClockInput{Latitude: f64(-6.2), Longitude: f64(106.8), AccuracyMeters: 5, Offline: true, ClientTime: &future, Reason: "x"}); httpStatus(err) != http.StatusUnprocessableEntity {
		t.Fatalf("future offline event must be refused, got %v", err)
	}
}

func TestReviewPermissions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	svc, repo := newSvc(now)
	out, err := svc.ClockIn(as("emp", tenancy.RoleEmployee), ClockInput{Latitude: f64(-6.3), Longitude: f64(106.8), AccuracyMeters: 5, Reason: "site"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RejectEvent(as("peer", tenancy.RoleManager), out.ID, RejectInput{Note: "no"}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("a manager of someone else must not review, got %v", err)
	}
	if _, err := svc.ApproveEvent(as("emp", tenancy.RoleHR), out.ID, ReviewInput{}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("self-approval must be forbidden even for HR, got %v", err)
	}
	r, err := svc.RejectEvent(as("boss", tenancy.RoleManager), out.ID, RejectInput{Note: "not at site"})
	if err != nil || r.Status != StatusRejected || r.ReviewNote != "not at site" {
		t.Fatalf("direct manager reject = %+v, %v", r, err)
	}
	if _, err := svc.ApproveEvent(as("x", tenancy.RoleHR), out.ID, ReviewInput{}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("reviewed events are final, got %v", err)
	}
	// A rejected clock-in does not block a new one (resubmission).
	if _, err := svc.ClockIn(as("emp", tenancy.RoleEmployee), ClockInput{Latitude: f64(-6.2), Longitude: f64(106.8), AccuracyMeters: 5}); err != nil {
		t.Fatalf("resubmit after rejection: %v", err)
	}
	if len(repo.events) != 2 {
		t.Fatalf("events = %d", len(repo.events))
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
