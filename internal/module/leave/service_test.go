package leave

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// ---- in-memory collaborators ----

type memRepo struct {
	Repository
	types    map[string]Type
	balances map[string]Balance
	requests map[string]Request
	days     map[string]Day
}

func newMemRepo() *memRepo {
	return &memRepo{types: map[string]Type{}, balances: map[string]Balance{}, requests: map[string]Request{}, days: map[string]Day{}}
}

func (m *memRepo) LockEmployee(context.Context, string) error    { return nil }
func (m *memRepo) LockEmployees(context.Context, []string) error { return nil }
func (m *memRepo) CreateType(_ context.Context, t Type) error    { m.types[t.ID] = t; return nil }
func (m *memRepo) UpdateType(_ context.Context, t Type) error    { m.types[t.ID] = t; return nil }
func (m *memRepo) GetType(_ context.Context, id string) (Type, error) {
	t, ok := m.types[id]
	if !ok {
		return Type{}, database.ErrNotFound
	}
	return t, nil
}
func (m *memRepo) TypesByIDs(_ context.Context, ids []string) (map[string]Type, error) {
	out := map[string]Type{}
	for _, id := range ids {
		if t, ok := m.types[id]; ok {
			out[id] = t
		}
	}
	return out, nil
}
func (m *memRepo) ListTypes(_ context.Context, f TypeFilter) ([]Type, int64, error) {
	var out []Type
	for _, t := range m.types {
		if !f.ActiveOnly || t.IsActive {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, int64(len(out)), nil
}
func (m *memRepo) TypeCodeTaken(_ context.Context, code, except string) (bool, error) {
	for _, t := range m.types {
		if t.Code == code && t.ID != except {
			return true, nil
		}
	}
	return false, nil
}
func (m *memRepo) TypeInUse(_ context.Context, id string) (bool, error) {
	for _, r := range m.requests {
		if r.LeaveTypeID == id {
			return true, nil
		}
	}
	for _, b := range m.balances {
		if b.LeaveTypeID == id {
			return true, nil
		}
	}
	return false, nil
}
func (m *memRepo) DeleteType(_ context.Context, id string, _ time.Time) error {
	delete(m.types, id)
	return nil
}
func (m *memRepo) CreateBalance(_ context.Context, b Balance) error { m.balances[b.ID] = b; return nil }
func (m *memRepo) UpdateBalance(_ context.Context, b Balance) error { m.balances[b.ID] = b; return nil }
func (m *memRepo) GetBalance(_ context.Context, emp, typ string, year int, _ bool) (Balance, error) {
	for _, b := range m.balances {
		if b.EmployeeID == emp && b.LeaveTypeID == typ && b.BalanceYear == year {
			return b, nil
		}
	}
	return Balance{}, database.ErrNotFound
}
func (m *memRepo) ListBalances(_ context.Context, f BalanceFilter) ([]Balance, int64, error) {
	var out []Balance
	for _, b := range m.balances {
		if (f.EmployeeIDs == nil || slices.Contains(f.EmployeeIDs, b.EmployeeID)) && (f.Year == 0 || b.BalanceYear == f.Year) &&
			(f.TypeID == "" || b.LeaveTypeID == f.TypeID) {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].EmployeeID+out[i].LeaveTypeID < out[j].EmployeeID+out[j].LeaveTypeID
	})
	return out, int64(len(out)), nil
}
func (m *memRepo) CreateRequest(_ context.Context, r Request, days []Day) error {
	m.requests[r.ID] = r
	for _, d := range days {
		m.days[d.ID] = d
	}
	return nil
}
func (m *memRepo) UpdateRequest(_ context.Context, r Request) error { m.requests[r.ID] = r; return nil }
func (m *memRepo) GetRequest(_ context.Context, id string) (Request, error) {
	r, ok := m.requests[id]
	if !ok {
		return Request{}, database.ErrNotFound
	}
	return r, nil
}
func (m *memRepo) ListRequests(_ context.Context, f RequestFilter) ([]Request, int64, error) {
	var out []Request
	for _, r := range m.requests {
		switch {
		case f.EmployeeIDs != nil && !slices.Contains(f.EmployeeIDs, r.EmployeeID):
		case f.ExcludeEmployee != "" && r.EmployeeID == f.ExcludeEmployee:
		case f.Status != "" && r.Status != f.Status:
		case f.TypeID != "" && r.LeaveTypeID != f.TypeID:
		default:
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, int64(len(out)), nil
}
func (m *memRepo) RequestDays(_ context.Context, id string) ([]Day, error) {
	var out []Day
	for _, d := range m.days {
		if d.LeaveRequestID == id {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LeaveDate.Before(out[j].LeaveDate) })
	return out, nil
}
func (m *memRepo) DayRows(_ context.Context, f DayFilter) ([]DayRow, error) {
	var out []DayRow
	for _, d := range m.days {
		r := m.requests[d.LeaveRequestID]
		if !slices.Contains(f.Statuses, r.Status) || (f.EmployeeIDs != nil && !slices.Contains(f.EmployeeIDs, d.EmployeeID)) ||
			(f.TypeID != "" && d.LeaveTypeID != f.TypeID) || (!f.From.IsZero() && d.LeaveDate.Before(f.From)) ||
			(!f.To.IsZero() && d.LeaveDate.After(f.To)) {
			continue
		}
		out = append(out, DayRow{LeaveRequestID: d.LeaveRequestID, EmployeeID: d.EmployeeID, LeaveTypeID: d.LeaveTypeID, LeaveDate: d.LeaveDate, Units: d.Units, Status: r.Status})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LeaveDate.String()+out[i].EmployeeID < out[j].LeaveDate.String()+out[j].EmployeeID
	})
	return out, nil
}

type fakeEmployees struct{ m map[string]employee.Brief }

func (f fakeEmployees) Brief(_ context.Context, id string) (employee.Brief, error) {
	b, ok := f.m[id]
	if !ok {
		return employee.Brief{}, database.ErrNotFound
	}
	return b, nil
}
func (f fakeEmployees) Briefs(_ context.Context, ids []string, dept, manager string) ([]employee.Brief, error) {
	var out []employee.Brief
	for _, b := range f.m {
		if (ids == nil || slices.Contains(ids, b.ID)) && (dept == "" || b.DepartmentID == dept) && (manager == "" || b.ManagerID == manager) {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

type fakeSchedule struct {
	plan     map[string]map[civil.Date]roster.Day
	holidays map[civil.Date]string
}

func (f fakeSchedule) Schedule(context.Context, []string, civil.Date, civil.Date, *time.Location) (map[string]map[civil.Date]roster.Day, map[civil.Date]string, error) {
	return f.plan, f.holidays, nil
}

type fixedSettings struct{ s tenant.Setting }

func (f fixedSettings) Settings(context.Context) (tenant.Setting, error) { return f.s, nil }

type noAudit struct{}

func (noAudit) Record(context.Context, string, string, string, any) error { return nil }

type txNoop struct{}

func (txNoop) InTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type memFiles struct{ objs map[string][]byte }

func (m *memFiles) Put(_ context.Context, key string, r io.Reader, _ string) error {
	b, _ := io.ReadAll(r)
	m.objs[key] = b
	return nil
}
func (m *memFiles) Open(_ context.Context, key string) (io.ReadCloser, error) {
	b, ok := m.objs[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

type recorder struct{ msgs []notify.Message }

func (r *recorder) Notify(_ context.Context, m notify.Message) error {
	r.msgs = append(r.msgs, m)
	return nil
}

// ---- fixture ----

const (
	annualID = "00000000-0000-4000-8000-0000000000a1"
	sickID   = "00000000-0000-4000-8000-0000000000a2"
	unpaidID = "00000000-0000-4000-8000-0000000000a3"
)

type env struct {
	svc      *Service
	repo     *memRepo
	notes    *recorder
	files    *memFiles
	settings *tenant.Setting
	sched    *fakeSchedule
}

// newEnv builds a service on Monday 2026-11-30 10:00 Jakarta with a 12-day annual quota type, a
// sick type that needs an attachment and an unpaid type. Employees: emp (active, managed by boss),
// boss (manager, no manager), peer (managed by other), hr (HR user's employee), gone (inactive).
func newEnv(t *testing.T) *env {
	t.Helper()
	now := time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	repo := newMemRepo()
	repo.types[annualID] = Type{ID: annualID, Code: "ANNUAL", Name: "Annual", IsPaid: true, DefaultAnnualQuota: 12, AllowHalfDay: true, IsActive: true}
	repo.types[sickID] = Type{ID: sickID, Code: "SICK", Name: "Sick", IsPaid: true, DefaultAnnualQuota: 10, RequiresAttachment: true, IsActive: true}
	repo.types[unpaidID] = Type{ID: unpaidID, Code: "UNPAID", Name: "Unpaid", IsPaid: false, AllowHalfDay: true, IsActive: true}
	set := tenant.DefaultSetting("Asia/Jakarta", "en")
	sched := &fakeSchedule{plan: map[string]map[civil.Date]roster.Day{}, holidays: map[civil.Date]string{d("2027-01-01"): "New Year"}}
	notes := &recorder{}
	files := &memFiles{objs: map[string][]byte{}}
	svc := NewService(Deps{
		Repo: repo, Tx: txNoop{}, Schedule: sched, Settings: fixedSettings{set}, Files: files, Notifier: notes, Audit: noAudit{},
		Config: Config{BackdateDays: 7, MaxRangeDays: 366, MaxUploadBytes: 1 << 20},
		Employees: fakeEmployees{m: map[string]employee.Brief{
			"emp":  {ID: "emp", EmployeeNumber: "E1", FullName: "Eve", Status: employee.StatusActive, ManagerID: "boss", DepartmentID: "ops"},
			"emp2": {ID: "emp2", EmployeeNumber: "E2", FullName: "Evan", Status: employee.StatusActive, ManagerID: "boss", DepartmentID: "ops"},
			"boss": {ID: "boss", EmployeeNumber: "E3", FullName: "Bob", Status: employee.StatusActive, DepartmentID: "ops"},
			"peer": {ID: "peer", EmployeeNumber: "E4", FullName: "Pat", Status: employee.StatusActive, ManagerID: "other", DepartmentID: "wh"},
			"hr":   {ID: "hr", EmployeeNumber: "E5", FullName: "Hana", Status: employee.StatusActive, DepartmentID: "hr"},
			"gone": {ID: "gone", EmployeeNumber: "E6", FullName: "Gil", Status: employee.StatusInactive, ManagerID: "boss", DepartmentID: "ops"},
		}},
	}).WithClock(func() time.Time { return now })
	e := &env{svc: svc, repo: repo, notes: notes, files: files, sched: sched}
	e.settings = &set
	return e
}

func (e *env) setNow(t time.Time) { e.svc.WithClock(func() time.Time { return t }) }

func (e *env) allocate(emp, typ string, year int, days float64) {
	e.repo.balances[emp+typ+string(rune(year))] = Balance{ID: emp + typ + string(rune(year)), EmployeeID: emp, LeaveTypeID: typ, BalanceYear: year, Entitlement: days}
}

func (e *env) balance(t *testing.T, emp, typ string, year int) Balance {
	t.Helper()
	b, err := e.repo.GetBalance(context.Background(), emp, typ, year, false)
	if err != nil {
		t.Fatalf("balance %s/%s/%d: %v", emp, typ, year, err)
	}
	return b
}

func as(empID string, role tenancy.Role) context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, UserID: "u-" + empID, TenantID: "t1", Role: role, EmployeeID: empID})
}

func status(err error) int {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func req(typ, start, end string) CreateRequestInput {
	return CreateRequestInput{LeaveTypeID: typ, StartDate: start, EndDate: end, Reason: "family event"}
}

func pdf() *Upload {
	return &Upload{FileName: "note.pdf", ContentType: "application/pdf", Size: 4, Body: strings.NewReader("%PDF")}
}

// ---- submit (FR-5.3) and balance reservation (FR-5.5) ----

func TestSubmitReservesAndApproveDeducts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	out, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-03"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusPending || out.Days != 3 || len(out.Breakdown) != 3 {
		t.Fatalf("created = %+v", out)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 3 || b.Used != 0 || b.Remaining() != 9 {
		t.Fatalf("after submit: %+v", b)
	}
	if len(e.notes.msgs) != 1 || e.notes.msgs[0].Type != notify.TypeLeaveSubmitted || !slices.Contains(e.notes.msgs[0].EmployeeIDs, "boss") {
		t.Fatalf("approver notification = %+v", e.notes.msgs)
	}
	ok, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), out.ID, ApproveRequestInput{Note: "enjoy"})
	if err != nil || ok.Status != StatusApproved || ok.ReviewNote != "enjoy" {
		t.Fatalf("approve = %+v, %v", ok, err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 0 || b.Used != 3 || b.Remaining() != 9 {
		t.Fatalf("after approve: %+v", b)
	}
	last := e.notes.msgs[len(e.notes.msgs)-1]
	if last.Type != notify.TypeLeaveReviewed || !slices.Contains(last.EmployeeIDs, "emp") {
		t.Fatalf("employee notification = %+v", last)
	}
	if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), out.ID, ApproveRequestInput{}); status(err) != http.StatusConflict {
		t.Fatalf("reviewed requests are final, got %v", err)
	}
}

func TestRejectReleasesAndNeedsNoteAtHandlerLevel(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	out, _ := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-02"), nil)
	r, err := e.svc.RejectRequest(as("hr", tenancy.RoleHR), out.ID, RejectRequestInput{Note: "peak season"})
	if err != nil || r.Status != StatusRejected || r.ReviewNote != "peak season" {
		t.Fatalf("reject = %+v, %v", r, err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 0 || b.Used != 0 || b.Remaining() != 12 {
		t.Fatalf("after reject: %+v", b)
	}
	// The released days can be requested again (the rejected request no longer blocks the dates).
	if _, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-02"), nil); err != nil {
		t.Fatalf("resubmit after rejection: %v", err)
	}
}

func TestInsufficientBalance(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 2)
	_, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-03"), nil)
	if status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %v", err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 0 {
		t.Fatalf("a failed request must not reserve: %+v", b)
	}
	if len(e.repo.requests) != 0 {
		t.Fatal("a failed request must not be stored")
	}
}

func TestNoBalanceAllocatedBlocksTrackedTypesOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-01"), nil); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("tracked type without balance = %v", err)
	}
	out, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(unpaidID, "2026-12-01", "2026-12-01"), nil)
	if err != nil {
		t.Fatalf("unpaid leave has no balance: %v", err)
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	if len(e.repo.balances) != 0 {
		t.Fatalf("unpaid leave must not create balances: %+v", e.repo.balances)
	}
}

func TestCrossYearUsesBothBalances(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	e.allocate("emp", annualID, 2027, 12)
	// Wed 2026-12-30 .. Tue 2027-01-05: Dec 30, 31 + Jan 4, 5 (Jan 1 holiday, Jan 2-3 weekend).
	out, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-30", "2027-01-05"), nil)
	if err != nil || out.Days != 4 {
		t.Fatalf("cross-year request = %+v, %v", out, err)
	}
	if a, b := e.balance(t, "emp", annualID, 2026), e.balance(t, "emp", annualID, 2027); a.Pending != 2 || b.Pending != 2 {
		t.Fatalf("pending 2026=%v 2027=%v, want 2 and 2", a.Pending, b.Pending)
	}
	if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	if a, b := e.balance(t, "emp", annualID, 2026), e.balance(t, "emp", annualID, 2027); a.Used != 2 || b.Used != 2 || a.Pending != 0 || b.Pending != 0 {
		t.Fatalf("used 2026=%+v 2027=%+v", a, b)
	}
}

func TestCrossYearFailsAtomicallyWhenOneYearMissing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12) // 2027 not allocated
	if _, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-30", "2027-01-05"), nil); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %v", err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 0 {
		t.Fatalf("2026 must stay untouched when 2027 fails: %+v", b)
	}
}

func TestRequestRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	e.allocate("emp", sickID, 2026, 10)
	emp := as("emp", tenancy.RoleEmployee)

	for _, tc := range []struct {
		name string
		ctx  context.Context
		in   CreateRequestInput
		file *Upload
		want int
	}{
		{"end before start", emp, req(annualID, "2026-12-03", "2026-12-01"), nil, 422},
		{"too far in the past", emp, req(annualID, "2026-11-20", "2026-11-20"), nil, 422},
		{"within the backdate window", emp, req(annualID, "2026-11-25", "2026-11-25"), nil, 201},
		{"only a weekend", emp, req(annualID, "2026-12-05", "2026-12-06"), nil, 422},
		{"unknown type", emp, req("00000000-0000-4000-8000-0000000000ff", "2026-12-01", "2026-12-01"), nil, 422},
		{"attachment required", emp, req(sickID, "2026-12-08", "2026-12-08"), nil, 422},
		{"attachment wrong type", emp, req(sickID, "2026-12-08", "2026-12-08"), &Upload{FileName: "a.exe", ContentType: "application/x-msdownload", Size: 3, Body: strings.NewReader("abc")}, 422},
		{"attachment too big", emp, req(sickID, "2026-12-08", "2026-12-08"), &Upload{FileName: "a.pdf", ContentType: "application/pdf", Size: 2 << 20, Body: strings.NewReader("abc")}, 422},
		{"attachment ok", emp, req(sickID, "2026-12-08", "2026-12-08"), pdf(), 201},
		{"half day on a type that forbids it", emp, CreateRequestInput{LeaveTypeID: sickID, StartDate: "2026-12-09", EndDate: "2026-12-09", StartHalfDay: true, Reason: "dentist"}, pdf(), 422},
		{"both half flags on a single day", emp, CreateRequestInput{LeaveTypeID: annualID, StartDate: "2026-12-10", EndDate: "2026-12-10", StartHalfDay: true, EndHalfDay: true, Reason: "dentist"}, nil, 422},
		{"inactive employee", as("gone", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-01"), nil, 403},
		{"account without employee", as("", tenancy.RoleTenantAdmin), req(annualID, "2026-12-01", "2026-12-01"), nil, 403},
	} {
		_, err := e.svc.CreateRequest(tc.ctx, tc.in, tc.file)
		got := 201
		if err != nil {
			got = status(err)
		}
		if got != tc.want {
			t.Errorf("%s: status %d (%v), want %d", tc.name, got, err, tc.want)
		}
	}
	if n := len(e.files.objs); n != 1 {
		t.Errorf("stored attachments = %d, want 1 (only the accepted request)", n)
	}
}

func TestInactiveLeaveTypeRejected(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	typ := e.repo.types[unpaidID]
	typ.IsActive = false
	e.repo.types[unpaidID] = typ
	if _, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(unpaidID, "2026-12-01", "2026-12-01"), nil); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %v", err)
	}
}

func TestPublishedRosterAndHolidaysDriveTheCount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	e.sched.holidays[d("2026-12-02")] = "Company day"
	e.sched.plan["emp"] = map[civil.Date]roster.Day{
		d("2026-12-03"): {Type: roster.TypeDayOff},
		d("2026-12-05"): {Type: roster.TypeShift}, // Saturday shift
	}
	out, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-05"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Dec 1 counts, Dec 2 holiday, Dec 3 day off, Dec 4 counts, Dec 5 Saturday shift counts.
	if out.Days != 3 {
		t.Fatalf("days = %v (%+v)", out.Days, out.Breakdown)
	}
}

func TestOverlapDetection(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	emp := as("emp", tenancy.RoleEmployee)
	if _, err := e.svc.CreateRequest(emp, req(annualID, "2026-12-01", "2026-12-03"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateRequest(emp, req(annualID, "2026-12-03", "2026-12-04"), nil); status(err) != http.StatusConflict {
		t.Fatalf("overlap on Dec 3 = %v", err)
	}
	if _, err := e.svc.CreateRequest(emp, req(unpaidID, "2026-12-02", "2026-12-02"), nil); status(err) != http.StatusConflict {
		t.Fatalf("overlap is per employee, whatever the type = %v", err)
	}
	if _, err := e.svc.CreateRequest(emp, req(annualID, "2026-12-04", "2026-12-04"), nil); err != nil {
		t.Fatalf("adjacent request must work: %v", err)
	}
	// Another employee is not affected.
	e.allocate("emp2", annualID, 2026, 12)
	if _, err := e.svc.CreateRequest(as("emp2", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-03"), nil); err != nil {
		t.Fatalf("other employee: %v", err)
	}
}

func TestTwoHalfDaysShareOneDay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	emp := as("emp", tenancy.RoleEmployee)
	half := func() CreateRequestInput {
		in := req(annualID, "2026-12-08", "2026-12-08")
		in.StartHalfDay = true
		return in
	}
	for i := 0; i < 2; i++ {
		if _, err := e.svc.CreateRequest(emp, half(), nil); err != nil {
			t.Fatalf("half day #%d: %v", i+1, err)
		}
	}
	if _, err := e.svc.CreateRequest(emp, half(), nil); status(err) != http.StatusConflict {
		t.Fatalf("third half day = %v", err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 1 {
		t.Fatalf("two half days reserve one day: %+v", b)
	}
}

// ---- approval rules (FR-5.4) ----

func TestApproverRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	submit := func(emp string, day string) string {
		out, err := e.svc.CreateRequest(as(emp, tenancy.RoleEmployee), req(unpaidID, day, day), nil)
		if err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	id := submit("emp", "2026-12-01")

	if _, err := e.svc.ApproveRequest(as("emp", tenancy.RoleEmployee), id, ApproveRequestInput{}); status(err) != http.StatusForbidden {
		t.Fatalf("employee approving own = %v", err)
	}
	if _, err := e.svc.ApproveRequest(as("peer", tenancy.RoleManager), id, ApproveRequestInput{}); status(err) != http.StatusForbidden {
		t.Fatalf("manager of someone else = %v", err)
	}
	if _, err := e.svc.RejectRequest(as("emp2", tenancy.RoleEmployee), id, RejectRequestInput{Note: "no"}); status(err) != http.StatusForbidden {
		t.Fatalf("colleague = %v", err)
	}
	// An HR user with a request of their own cannot approve it, but another HR user can.
	hrOwn := submit("hr", "2026-12-02")
	if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), hrOwn, ApproveRequestInput{}); status(err) != http.StatusForbidden {
		t.Fatalf("HR approving own = %v", err)
	}
	if out, err := e.svc.ApproveRequest(as("", tenancy.RoleTenantAdmin), hrOwn, ApproveRequestInput{}); err != nil || out.Status != StatusApproved {
		t.Fatalf("tenant admin approving HR's request = %+v, %v", out, err)
	}
	// A manager's own request goes to HR; the direct manager of the employee can approve.
	if out, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), id, ApproveRequestInput{}); err != nil || out.Status != StatusApproved {
		t.Fatalf("direct manager = %+v, %v", out, err)
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), "missing", ApproveRequestInput{}); status(err) != http.StatusNotFound {
		t.Fatalf("unknown request = %v", err)
	}
}

func TestHROnlyApproverMode(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	set := tenant.DefaultSetting("Asia/Jakarta", "en")
	set.ApproverMode = tenant.ApproverHROnly
	e.svc.settings = fixedSettings{set}
	out, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(unpaidID, "2026-12-01", "2026-12-01"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := e.notes.msgs[0]; len(m.EmployeeIDs) != 0 {
		t.Fatalf("hr_only mode must not notify the manager: %+v", m)
	}
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), out.ID, ApproveRequestInput{}); status(err) != http.StatusForbidden {
		t.Fatalf("manager in hr_only mode = %v", err)
	}
	inbox, err := e.svc.Inbox(as("boss", tenancy.RoleManager), ListRequestsInput{})
	if err != nil || len(inbox.Items) != 0 {
		t.Fatalf("manager inbox in hr_only mode = %+v, %v", inbox, err)
	}
	if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatalf("HR in hr_only mode: %v", err)
	}
}

func TestInboxShowsOnlyWhatTheCallerCanDecide(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, c := range []struct{ emp, day string }{{"emp", "2026-12-01"}, {"emp2", "2026-12-02"}, {"peer", "2026-12-03"}, {"hr", "2026-12-04"}} {
		if _, err := e.svc.CreateRequest(as(c.emp, tenancy.RoleEmployee), req(unpaidID, c.day, c.day), nil); err != nil {
			t.Fatal(err)
		}
	}
	names := func(ctx context.Context) []string {
		out, err := e.svc.Inbox(ctx, ListRequestsInput{})
		if err != nil {
			t.Fatal(err)
		}
		var n []string
		for _, r := range out.Items {
			n = append(n, r.EmployeeName)
		}
		sort.Strings(n)
		return n
	}
	if got := names(as("boss", tenancy.RoleManager)); !slices.Equal(got, []string{"Eve", "Evan"}) && !slices.Equal(got, []string{"Evan", "Eve"}) {
		t.Fatalf("manager inbox = %v", got)
	}
	if got := names(as("hr", tenancy.RoleHR)); len(got) != 3 || slices.Contains(got, "Hana") {
		t.Fatalf("HR inbox must hold everybody but HR's own request: %v", got)
	}
	if got := names(as("", tenancy.RoleTenantAdmin)); len(got) != 4 {
		t.Fatalf("tenant admin inbox = %v", got)
	}
	// The inbox hides requests once decided.
	mine, _ := e.svc.MyRequests(as("emp", tenancy.RoleEmployee), ListRequestsInput{})
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), mine.Items[0].ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	if got := names(as("boss", tenancy.RoleManager)); len(got) != 1 {
		t.Fatalf("manager inbox after approval = %v", got)
	}
}

// ---- cancel (FR-5.5) ----

func TestEmployeeCancelsPendingAndReleases(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	out, _ := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-02"), nil)
	if _, err := e.svc.CancelRequest(as("emp2", tenancy.RoleEmployee), out.ID, CancelRequestInput{}); status(err) != http.StatusNotFound {
		t.Fatalf("someone else cancelling = %v", err)
	}
	if _, err := e.svc.CancelRequest(as("boss", tenancy.RoleManager), out.ID, CancelRequestInput{}); status(err) != http.StatusNotFound {
		t.Fatalf("manager cancelling = %v", err)
	}
	c, err := e.svc.CancelRequest(as("emp", tenancy.RoleEmployee), out.ID, CancelRequestInput{Note: "plans changed"})
	if err != nil || c.Status != StatusCancelled {
		t.Fatalf("cancel = %+v, %v", c, err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 0 || b.Remaining() != 12 {
		t.Fatalf("after cancel: %+v", b)
	}
	if _, err := e.svc.CancelRequest(as("emp", tenancy.RoleEmployee), out.ID, CancelRequestInput{}); status(err) != http.StatusConflict {
		t.Fatalf("cancelling twice = %v", err)
	}
}

func TestHRCancelsApprovedFutureRequestAndRestores(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	out, _ := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-03"), nil)
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CancelRequest(as("emp", tenancy.RoleEmployee), out.ID, CancelRequestInput{Note: "changed my mind"}); status(err) != http.StatusForbidden {
		t.Fatalf("employee cancelling approved = %v", err)
	}
	if _, err := e.svc.CancelRequest(as("hr", tenancy.RoleHR), out.ID, CancelRequestInput{}); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("HR cancel without a note = %v", err)
	}
	c, err := e.svc.CancelRequest(as("hr", tenancy.RoleHR), out.ID, CancelRequestInput{Note: "business need"})
	if err != nil || c.Status != StatusCancelled || c.CancelNote != "business need" {
		t.Fatalf("HR cancel = %+v, %v", c, err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Used != 0 || b.Remaining() != 12 {
		t.Fatalf("balance must be restored: %+v", b)
	}
	if last := e.notes.msgs[len(e.notes.msgs)-1]; last.Type != notify.TypeLeaveCancelled || !slices.Contains(last.EmployeeIDs, "emp") {
		t.Fatalf("employee must be told: %+v", last)
	}
}

func TestApprovedRequestThatStartedCannotBeCancelled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	out, _ := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-03"), nil)
	if _, err := e.svc.ApproveRequest(as("hr", tenancy.RoleHR), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	e.setNow(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)) // the start date is today
	if _, err := e.svc.CancelRequest(as("hr", tenancy.RoleHR), out.ID, CancelRequestInput{Note: "too late"}); status(err) != http.StatusConflict {
		t.Fatalf("started request = %v", err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Used != 3 {
		t.Fatalf("balance must stay deducted: %+v", b)
	}
}

func TestHRCannotCancelOwnApprovedRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	out, err := e.svc.CreateRequest(as("hr", tenancy.RoleEmployee), req(unpaidID, "2026-12-01", "2026-12-01"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ApproveRequest(as("", tenancy.RoleTenantAdmin), out.ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CancelRequest(as("hr", tenancy.RoleHR), out.ID, CancelRequestInput{Note: "undo"}); status(err) != http.StatusForbidden {
		t.Fatalf("HR cancelling own approved = %v", err)
	}
}

// ---- visibility ----

func TestRequestVisibility(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	out, _ := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(unpaidID, "2026-12-01", "2026-12-01"), nil)
	for _, c := range []struct {
		who  context.Context
		want int
	}{
		{as("emp", tenancy.RoleEmployee), 200}, {as("boss", tenancy.RoleManager), 200}, {as("hr", tenancy.RoleHR), 200},
		{as("", tenancy.RoleTenantAdmin), 200}, {as("peer", tenancy.RoleManager), 404}, {as("emp2", tenancy.RoleEmployee), 404},
	} {
		_, err := e.svc.GetRequest(c.who, out.ID)
		got := 200
		if err != nil {
			got = status(err)
		}
		if got != c.want {
			t.Errorf("GetRequest as %+v = %d, want %d", c.who, got, c.want)
		}
	}
	if _, _, err := e.svc.OpenAttachment(as("emp", tenancy.RoleEmployee), out.ID); status(err) != http.StatusNotFound {
		t.Fatalf("no attachment = %v", err)
	}
}

func TestAttachmentRoundTrip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", sickID, 2026, 10)
	out, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(sickID, "2026-12-01", "2026-12-01"), pdf())
	if err != nil || !out.HasAttachment || out.AttachmentName != "note.pdf" {
		t.Fatalf("create = %+v, %v", out, err)
	}
	r, rc, err := e.svc.OpenAttachment(as("boss", tenancy.RoleManager), out.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	body, _ := io.ReadAll(rc)
	if string(body) != "%PDF" || r.AttachmentContentType != "application/pdf" {
		t.Fatalf("attachment = %q (%s)", body, r.AttachmentContentType)
	}
	if _, _, err := e.svc.OpenAttachment(as("emp2", tenancy.RoleEmployee), out.ID); status(err) != http.StatusNotFound {
		t.Fatalf("colleague opening the attachment = %v", err)
	}
}

// ---- balances (FR-5.2) ----

func TestAllocateBalance(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hr := as("hr", tenancy.RoleHR)
	f := func(v float64) *float64 { return &v }
	in := AllocateBalanceInput{EmployeeID: "emp", LeaveTypeID: annualID, Year: 2026, Mode: "set", Days: f(10), Note: "annual grant"}
	out, err := e.svc.AllocateBalance(hr, in)
	if err != nil || out.Entitlement != 10 || out.Remaining != 10 || out.EmployeeName != "Eve" {
		t.Fatalf("set = %+v, %v", out, err)
	}
	in.Mode, in.Days, in.Note = "adjust", f(2.5), "carry-over"
	if out, err = e.svc.AllocateBalance(hr, in); err != nil || out.Entitlement != 12.5 || out.Note != "carry-over" {
		t.Fatalf("adjust = %+v, %v", out, err)
	}
	// Use 3 days, then try to cut the entitlement below used + pending.
	if _, err := e.svc.CreateRequest(as("emp", tenancy.RoleEmployee), req(annualID, "2026-12-01", "2026-12-03"), nil); err != nil {
		t.Fatal(err)
	}
	in.Mode, in.Days = "set", f(2)
	if _, err := e.svc.AllocateBalance(hr, in); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("entitlement below pending = %v", err)
	}
	in.Days = f(3)
	if out, err = e.svc.AllocateBalance(hr, in); err != nil || out.Remaining != 0 {
		t.Fatalf("exact fit = %+v, %v", out, err)
	}
	in.Days = f(1.3)
	if _, err := e.svc.AllocateBalance(hr, in); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("non half-day step = %v", err)
	}
	in.LeaveTypeID, in.Days = unpaidID, f(5)
	if _, err := e.svc.AllocateBalance(hr, in); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("balance of an unpaid type = %v", err)
	}
	in.LeaveTypeID, in.EmployeeID = annualID, "nobody"
	if _, err := e.svc.AllocateBalance(hr, in); status(err) != http.StatusNotFound {
		t.Fatalf("unknown employee = %v", err)
	}
	if len(e.repo.balances) != 1 {
		t.Fatalf("balances = %d, want 1 (no duplicate rows)", len(e.repo.balances))
	}
}

func TestAllocateYear(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hr := as("hr", tenancy.RoleHR)
	e.allocate("emp", annualID, 2026, 5) // already allocated: must be skipped, not overwritten
	out, err := e.svc.AllocateYear(hr, AllocateYearInput{Year: 2026})
	if err != nil {
		t.Fatal(err)
	}
	// Active employees: emp, emp2, boss, peer, hr = 5; tracked active types: ANNUAL and SICK -> 10 slots, 1 existing.
	if out.Created != 9 || out.Skipped != 1 {
		t.Fatalf("allocate year = %+v", out)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Entitlement != 5 {
		t.Fatalf("existing balance overwritten: %+v", b)
	}
	if b := e.balance(t, "emp2", sickID, 2026); b.Entitlement != 10 {
		t.Fatalf("sick quota = %+v", b)
	}
	if _, err := e.repo.GetBalance(context.Background(), "gone", annualID, 2026, false); !errors.Is(err, database.ErrNotFound) {
		t.Fatal("inactive employees get no balance")
	}
	again, err := e.svc.AllocateYear(hr, AllocateYearInput{Year: 2026})
	if err != nil || again.Created != 0 || again.Skipped != 10 {
		t.Fatalf("repeat run = %+v, %v", again, err)
	}
	if _, err := e.svc.AllocateYear(hr, AllocateYearInput{Year: 2026, LeaveTypeID: unpaidID}); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("untracked type = %v", err)
	}
}

func TestBalanceListsAreScoped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, id := range []string{"emp", "emp2", "peer"} {
		e.allocate(id, annualID, 2026, 12)
	}
	mine, err := e.svc.MyBalances(as("emp", tenancy.RoleEmployee), MyBalancesInput{Year: 2026})
	if err != nil || len(mine) != 1 || mine[0].EmployeeID != "emp" || mine[0].LeaveTypeCode != "ANNUAL" {
		t.Fatalf("my balances = %+v, %v", mine, err)
	}
	team, err := e.svc.ListBalances(as("boss", tenancy.RoleManager), ListBalancesInput{Year: 2026})
	if err != nil || len(team.Items) != 2 {
		t.Fatalf("manager sees the team only: %+v, %v", team, err)
	}
	all, err := e.svc.ListBalances(as("hr", tenancy.RoleHR), ListBalancesInput{Year: 2026})
	if err != nil || len(all.Items) != 3 {
		t.Fatalf("HR sees all: %+v, %v", all, err)
	}
	wh, err := e.svc.ListBalances(as("hr", tenancy.RoleHR), ListBalancesInput{Year: 2026, DepartmentID: "wh"})
	if err != nil || len(wh.Items) != 1 || wh.Items[0].EmployeeID != "peer" {
		t.Fatalf("department filter: %+v, %v", wh, err)
	}
}

// ---- reports (FR-5.7) ----

func TestCalendarScopes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, c := range []struct{ emp, day string }{{"emp", "2026-12-01"}, {"emp2", "2026-12-01"}, {"boss", "2026-12-02"}, {"peer", "2026-12-01"}} {
		if _, err := e.svc.CreateRequest(as(c.emp, tenancy.RoleEmployee), req(unpaidID, c.day, c.day), nil); err != nil {
			t.Fatal(err)
		}
	}
	mine, _ := e.svc.MyRequests(as("emp2", tenancy.RoleEmployee), ListRequestsInput{})
	if _, err := e.svc.ApproveRequest(as("boss", tenancy.RoleManager), mine.Items[0].ID, ApproveRequestInput{}); err != nil {
		t.Fatal(err)
	}
	count := func(ctx context.Context, in CalendarInput) int {
		out, err := e.svc.Calendar(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, day := range out.Days {
			n += len(day.Entries)
		}
		return n
	}
	in := CalendarInput{StartDate: "2026-12-01", EndDate: "2026-12-31"}
	if n := count(as("emp", tenancy.RoleEmployee), in); n != 1 {
		t.Errorf("employee sees %d entries, want only own", n)
	}
	if n := count(as("boss", tenancy.RoleManager), in); n != 3 {
		t.Errorf("manager sees %d entries, want team + self", n)
	}
	if n := count(as("hr", tenancy.RoleHR), in); n != 4 {
		t.Errorf("HR sees %d entries, want all", n)
	}
	in.Status = StatusApproved
	if n := count(as("hr", tenancy.RoleHR), in); n != 1 {
		t.Errorf("approved-only = %d, want 1", n)
	}
	in.Status, in.DepartmentID = "", "wh"
	if n := count(as("hr", tenancy.RoleHR), in); n != 1 {
		t.Errorf("department filter = %d, want 1", n)
	}
	out, _ := e.svc.Calendar(as("hr", tenancy.RoleHR), CalendarInput{StartDate: "2026-12-01", EndDate: "2026-12-31"})
	if len(out.Days) != 2 || out.Days[0].Date.String() != "2026-12-01" || len(out.Days[0].Entries) != 3 {
		t.Fatalf("grouping by date: %+v", out.Days)
	}
	if _, err := e.svc.Calendar(as("hr", tenancy.RoleHR), CalendarInput{StartDate: "2026-01-01", EndDate: "2026-12-31"}); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("range too long = %v", err)
	}
}

func TestBalanceExportNeutralisesFormulas(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.svc.employees.(fakeEmployees).m["emp"] = employee.Brief{ID: "emp", EmployeeNumber: "E1", FullName: `=HYPERLINK("http://evil","x")`,
		Status: employee.StatusActive, ManagerID: "boss", DepartmentID: "ops"}
	e.svc.departments = fakeDepartments{}
	e.allocate("emp", annualID, 2026, 12)
	data, name, err := e.svc.ExportBalances(as("hr", tenancy.RoleHR), ListBalancesInput{Year: 2026})
	if err != nil {
		t.Fatal(err)
	}
	csv := string(data)
	if !strings.Contains(csv, `"'=HYPERLINK(`) || strings.Contains(csv, ",=HYPERLINK") || name != "leave-balances-2026.csv" {
		t.Fatalf("csv = %s (%s)", csv, name)
	}
	if !strings.HasPrefix(csv, "employeeNumber,employeeName,department,") || !strings.Contains(csv, "Operations") {
		t.Fatalf("csv header/department = %s", csv)
	}
	for in, want := range map[string]string{"=1+1": "'=1+1", "+62 812-3456": "+62 812-3456", "@x": "'@x", "-5": "-5", "ok": "ok", "-cmd|x": "'-cmd|x"} {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakeDepartments struct{}

func (fakeDepartments) Lookup(context.Context) (organization.Lookup, error) {
	return organization.Lookup{Departments: map[string]organization.Department{"ops": {ID: "ops", Name: "Operations"}}}, nil
}

// ---- leave types (FR-5.1) ----

func TestLeaveTypeRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hr := as("hr", tenancy.RoleHR)
	in := CreateTypeInput{Code: "marriage", Name: "Marriage", IsPaid: true, DefaultAnnualQuota: 3}
	out, err := e.svc.CreateType(hr, in)
	if err != nil || out.Code != "MARRIAGE" || !out.IsActive || !out.TracksBalance {
		t.Fatalf("create = %+v, %v", out, err)
	}
	if _, err := e.svc.CreateType(hr, in); status(err) != http.StatusConflict {
		t.Fatalf("duplicate code = %v", err)
	}
	bad := in
	bad.Code, bad.IsPaid = "UNPAIDQ", false
	if _, err := e.svc.CreateType(hr, bad); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("unpaid with quota = %v", err)
	}
	bad = in
	bad.Code, bad.DefaultAnnualQuota = "ODD", 2.3
	if _, err := e.svc.CreateType(hr, bad); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("quota step = %v", err)
	}
	off := false
	in.Name, in.IsActive = "Marriage leave", &off
	up, err := e.svc.UpdateType(hr, out.ID, in)
	if err != nil || up.IsActive || up.Name != "Marriage leave" {
		t.Fatalf("update = %+v, %v", up, err)
	}
	if err := e.svc.DeleteType(hr, out.ID); err != nil {
		t.Fatalf("delete unused type: %v", err)
	}
	if _, err := e.svc.GetType(hr, out.ID); status(err) != http.StatusNotFound {
		t.Fatalf("deleted type = %v", err)
	}
	e.allocate("emp", annualID, 2026, 12)
	if err := e.svc.DeleteType(hr, annualID); status(err) != http.StatusConflict {
		t.Fatalf("delete type in use = %v", err)
	}
}

// ---- filed on behalf of an employee ----

func TestHRFilesOnBehalfAndApprovesInOneStep(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	in := req(annualID, "2026-12-01", "2026-12-02")
	in.EmployeeID, in.Approve = "emp", true
	out, err := e.svc.CreateRequest(as("hr", tenancy.RoleHR), in, nil)
	if err != nil || out.Status != StatusApproved || out.EmployeeID != "emp" {
		t.Fatalf("on behalf = %+v, %v", out, err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Used != 2 || b.Pending != 0 {
		t.Fatalf("balance = %+v", b)
	}
	last := e.notes.msgs[len(e.notes.msgs)-1]
	if last.Type != notify.TypeLeaveReviewed || !slices.Contains(last.EmployeeIDs, "emp") {
		t.Fatalf("the employee must be told: %+v", last)
	}
}

func TestHROnBehalfWithoutApproveStaysPendingForReview(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	in := req(annualID, "2026-12-01", "2026-12-01")
	in.EmployeeID = "emp"
	out, err := e.svc.CreateRequest(as("hr", tenancy.RoleHR), in, nil)
	if err != nil || out.Status != StatusPending {
		t.Fatalf("on behalf = %+v, %v", out, err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Pending != 1 {
		t.Fatalf("days must be reserved: %+v", b)
	}
}

func TestOnBehalfRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.allocate("emp", annualID, 2026, 12)
	e.allocate("hr", annualID, 2026, 12)
	for name, tc := range map[string]struct {
		ctx  context.Context
		emp  string
		appr bool
		want int
	}{
		"a manager cannot file for a report": {as("boss", tenancy.RoleManager), "emp", false, http.StatusForbidden},
		"an employee cannot file for a peer": {as("peer", tenancy.RoleEmployee), "emp", false, http.StatusForbidden},
		"an inactive employee is refused":    {as("hr", tenancy.RoleHR), "gone", false, http.StatusUnprocessableEntity},
		"an unknown employee is refused":     {as("hr", tenancy.RoleHR), "nobody", false, http.StatusUnprocessableEntity},
		"approve needs another employee":     {as("hr", tenancy.RoleHR), "", true, http.StatusUnprocessableEntity},
		"approve is not for your own":        {as("hr", tenancy.RoleHR), "hr", true, http.StatusUnprocessableEntity},
	} {
		in := req(annualID, "2026-12-01", "2026-12-01")
		in.EmployeeID, in.Approve = tc.emp, tc.appr
		if _, err := e.svc.CreateRequest(tc.ctx, in, nil); status(err) != tc.want {
			t.Errorf("%s: status = %d (%v), want %d", name, status(err), err, tc.want)
		}
	}
}

// ---- pro-rating and carry-over of the yearly allocation ----

func TestProRateQuota(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		join string
		want float64
	}{
		{"2025-06-15", 12}, // joined earlier: full quota
		{"2026-01-20", 12}, // January: 12 months
		{"2026-07-01", 6},  // July: 6 months
		{"2026-12-31", 1},  // December: 1 month
		{"2027-01-01", 0},  // joins after the year
		{"", 12},           // unknown join date: full quota
	} {
		var join civil.Date
		if tc.join != "" {
			join = d(tc.join)
		}
		if got := ProRateQuota(12, join, 2026); got != tc.want {
			t.Errorf("join %q: %v, want %v", tc.join, got, tc.want)
		}
	}
	// 10 days over 7 months = 5.83 -> rounded down to half a day.
	if got := ProRateQuota(10, d("2026-06-01"), 2026); got != 5.5 {
		t.Errorf("rounding: %v, want 5.5", got)
	}
}

func TestCarryOverDays(t *testing.T) {
	t.Parallel()
	prev := Balance{Entitlement: 12, Used: 5, Pending: 1} // 6 remaining
	for _, tc := range []struct{ max, want float64 }{{3, 3}, {6, 6}, {20, 6}} {
		if got := CarryOverDays(prev, tc.max); got != tc.want {
			t.Errorf("max %v: %v, want %v", tc.max, got, tc.want)
		}
	}
	if got := CarryOverDays(Balance{Entitlement: 2, Used: 3}, 5); got != 0 {
		t.Errorf("an overdrawn balance carries nothing, got %v", got)
	}
}

func TestAllocateYearCarryOverAndProRate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	hr := as("hr", tenancy.RoleHR)
	emps := e.svc.employees.(fakeEmployees).m
	for id, join := range map[string]string{"emp": "2025-01-10", "emp2": "2026-07-05", "boss": "2027-02-01", "peer": "2020-01-01", "hr": "2020-01-01"} {
		b := emps[id]
		b.JoinDate = d(join)
		emps[id] = b
	}
	e.repo.balances["p1"] = Balance{ID: "p1", EmployeeID: "emp", LeaveTypeID: annualID, BalanceYear: 2025, Entitlement: 12, Used: 4} // 8 left
	e.repo.balances["p2"] = Balance{ID: "p2", EmployeeID: "peer", LeaveTypeID: annualID, BalanceYear: 2025, Entitlement: 12, Used: 11}

	if _, err := e.svc.AllocateYear(hr, AllocateYearInput{Year: 2026, CarryOver: true}); status(err) != http.StatusUnprocessableEntity {
		t.Fatalf("carry-over without a cap = %v", err)
	}
	out, err := e.svc.AllocateYear(hr, AllocateYearInput{Year: 2026, LeaveTypeID: annualID, ProRate: true, CarryOver: true, CarryOverMax: 5})
	if err != nil {
		t.Fatal(err)
	}
	if b := e.balance(t, "emp", annualID, 2026); b.Entitlement != 17 { // 12 + min(8, 5)
		t.Fatalf("emp = %+v", b)
	}
	if b := e.balance(t, "peer", annualID, 2026); b.Entitlement != 13 { // 12 + 1
		t.Fatalf("peer = %+v", b)
	}
	if b := e.balance(t, "emp2", annualID, 2026); b.Entitlement != 6 { // joined July
		t.Fatalf("emp2 = %+v", b)
	}
	if _, err := e.repo.GetBalance(context.Background(), "boss", annualID, 2026, false); !errors.Is(err, database.ErrNotFound) {
		t.Fatal("someone who joins after the year gets no balance yet")
	}
	if out.CarriedDays != 6 || out.ProRatedRows != 1 {
		t.Fatalf("output = %+v", out)
	}
}
