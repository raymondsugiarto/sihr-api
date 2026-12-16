package tenant

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

func TestNormalizeCode(t *testing.T) {
	t.Parallel()
	reserved := []string{"ADMIN", "API"}
	tests := []struct {
		in   string
		want string
		err  error
	}{
		{"ACME", "ACME", nil},
		{"acme", "ACME", nil},
		{"  AcMe01  ", "ACME01", nil},
		{"ABCD", "ABCD", nil},
		{"ABCDEFGHIJKL", "ABCDEFGHIJKL", nil}, // 12
		{"ABC", "", ErrInvalidCode},           // too short
		{"ABCDEFGHIJKLM", "", ErrInvalidCode}, // 13
		{"AC-ME", "", ErrInvalidCode},
		{"AC ME", "", ErrInvalidCode},
		{"ÄCME", "", ErrInvalidCode}, // ASCII only
		{"admin", "", ErrReservedCode},
		{"Api1", "API1", nil},
	}
	for _, tc := range tests {
		got, err := NormalizeCode(tc.in, reserved)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("NormalizeCode(%q) = %q, %v; want %q, %v", tc.in, got, err, tc.want, tc.err)
		}
	}
}

func TestLifecycle(t *testing.T) {
	t.Parallel()
	ok := [][2]Status{{StatusTrial, StatusActive}, {StatusActive, StatusSuspended}, {StatusSuspended, StatusActive}, {StatusActive, StatusTerminated}}
	bad := [][2]Status{{StatusTerminated, StatusActive}, {StatusSuspended, StatusTrial}, {StatusActive, StatusTrial}, {StatusActive, StatusActive}}
	for _, p := range ok {
		if !CanTransition(p[0], p[1]) {
			t.Errorf("%s -> %s should be allowed", p[0], p[1])
		}
	}
	for _, p := range bad {
		if CanTransition(p[0], p[1]) {
			t.Errorf("%s -> %s should be refused", p[0], p[1])
		}
	}
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	for _, tc := range []struct {
		t    Tenant
		want error
	}{
		{Tenant{Status: StatusActive}, nil},
		{Tenant{Status: StatusTrial, TrialEndsAt: &future}, nil},
		{Tenant{Status: StatusTrial, TrialEndsAt: &past}, nil}, // expired trial keeps access: billing downgrades it to Gratis
		{Tenant{Status: StatusSuspended}, ErrSuspended},
		{Tenant{Status: StatusTerminated}, ErrTerminated},
	} {
		if err := tc.t.AccessError(now); !errors.Is(err, tc.want) {
			t.Errorf("AccessError(%s) = %v, want %v", tc.t.Status, err, tc.want)
		}
	}
	var ae *apperror.Error
	if !errors.As(AccessAppError(ErrSuspended), &ae) || ae.Status != http.StatusForbidden || !strings.Contains(ae.Message, "suspended") {
		t.Fatalf("suspended tenants must get a clear 403, got %v", ae)
	}
}

func TestCheckCapacity(t *testing.T) {
	t.Parallel()
	if err := CheckCapacity(25, 24, 1); err != nil {
		t.Fatalf("25th employee must fit: %v", err)
	}
	if err := CheckCapacity(25, 25, 1); err == nil {
		t.Fatal("26th employee must be refused")
	}
	if err := CheckCapacity(25, 20, 6); err == nil {
		t.Fatal("bulk import past the cap must be refused")
	}
	if err := CheckCapacity(0, 1000, 1); err != nil {
		t.Fatal("0 = unlimited")
	}
}

// ---- service test with an in-memory repository ----

type memRepo struct {
	Repository // unimplemented methods panic
	tenants    map[string]Tenant
	settings   map[string]Setting
}

func (m *memRepo) CodeTaken(_ context.Context, code string) (bool, error) {
	for _, t := range m.tenants {
		if t.Code == strings.ToUpper(code) {
			return true, nil
		}
	}
	return false, nil
}

func (m *memRepo) CreateTenant(_ context.Context, t Tenant) error { m.tenants[t.ID] = t; return nil }

func (m *memRepo) CreateSetting(ctx context.Context, s Setting) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	s.TenantID = tid
	m.settings[tid] = s
	return nil
}

func (m *memRepo) GetTenant(_ context.Context, id string) (Tenant, error) {
	t, ok := m.tenants[id]
	if !ok {
		return Tenant{}, database.ErrNotFound
	}
	return t, nil
}

type fakeAdmins struct{ tenantOf []string }

func (f *fakeAdmins) CreateTenantAdmin(ctx context.Context, _, _, _ string) (string, error) {
	tid, err := tenancy.TenantID(ctx)
	f.tenantOf = append(f.tenantOf, tid)
	return "admin-1", err
}

type noAudit struct{}

func (noAudit) Record(context.Context, string, string, string, any) error { return nil }

type noPlatformAudit struct{}

func (noPlatformAudit) Record(context.Context, string, string, string, any) error { return nil }

func TestSignup(t *testing.T) {
	t.Parallel()
	repo := &memRepo{tenants: map[string]Tenant{}, settings: map[string]Setting{}}
	admins := &fakeAdmins{}
	cfg := config.TenantConfig{TrialDays: 14, TrialMaxEmployees: 25, DefaultTimezone: "Asia/Jakarta", DefaultLocale: "en", ReservedCodes: []string{"ADMIN"}}
	svc := NewService(repo, database.NoopTransactor{}, admins, noAudit{}, noPlatformAudit{}, cfg)
	in := SignupInput{CompanyName: "Acme", CompanyCode: "acme", AdminFullName: "Ada", AdminEmail: "Ada@Acme.test", Password: "secret123"}

	out, err := svc.Signup(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Tenant.Code != "ACME" || out.Tenant.Status != StatusTrial || out.Tenant.MaxEmployees != 25 || out.Tenant.TrialEndsAt == nil {
		t.Fatalf("tenant = %+v", out.Tenant)
	}
	if s := repo.settings[out.Tenant.ID]; s.Timezone != "Asia/Jakarta" || s.WorkingDays != "1,2,3,4,5" {
		t.Fatalf("default settings = %+v", s)
	}
	if len(admins.tenantOf) != 1 || admins.tenantOf[0] != out.Tenant.ID {
		t.Fatalf("admin must be created inside the new tenant, got %v", admins.tenantOf)
	}

	for _, code := range []string{"ACME", "Acme", "admin"} {
		in.CompanyCode = code
		_, err := svc.Signup(context.Background(), in)
		var ae *apperror.Error
		if !errors.As(err, &ae) || ae.Status != http.StatusConflict || ae.Message != "company code is not available" {
			t.Fatalf("code %q: want 409 'not available', got %v", code, err)
		}
	}
	in.CompanyCode = "AC-ME"
	if _, err := svc.Signup(context.Background(), in); err == nil {
		t.Fatal("invalid code must fail validation")
	}
}
