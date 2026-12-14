package notification

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/database/dbtest"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// TestRepositorySQLIsTenantAndUserScoped checks the SQL in dry-run mode: every statement carries the
// caller's tenant_id and live-row filter, notification reads and writes are restricted to the
// owning user, and a client-supplied tenant is overwritten.
func TestRepositorySQLIsTenantAndUserScoped(t *testing.T) {
	db, rec := dbtest.DryRun(t)
	repo := NewGormRepository(db)
	ctx := tenancy.WithTenant(context.Background(), "tenant-A")
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	checks := []struct {
		name string
		run  func()
		want []string
	}{
		{"list", func() { _, _, _ = repo.ListNotifications(ctx, ListParams{UserID: "u1", UnreadOnly: true, Limit: 10}) },
			[]string{"notification.tenant_id = 'tenant-A'", "notification.deleted_at IS NULL", "notification.user_id = 'u1'", "read_at IS NULL", "ORDER BY notification.created_at DESC"}},
		{"unread count", func() { _, _ = repo.CountUnread(ctx, "u1") },
			[]string{"notification.tenant_id = 'tenant-A'", "notification.user_id = 'u1'", "read_at IS NULL"}},
		{"get", func() { _, _ = repo.GetNotification(ctx, "u1", "n1") },
			[]string{"notification.tenant_id = 'tenant-A'", "notification.user_id = 'u1'", "notification.id = 'n1'"}},
		{"mark read", func() { _ = repo.MarkRead(ctx, "u1", "n1", at) },
			[]string{"UPDATE", "notification.tenant_id = 'tenant-A'", "notification.user_id = 'u1'", "notification.id = 'n1'", "read_at IS NULL"}},
		{"mark all read", func() { _, _ = repo.MarkAllRead(ctx, "u1", at) },
			[]string{"UPDATE", "notification.tenant_id = 'tenant-A'", "notification.user_id = 'u1'", "read_at IS NULL"}},
		{"device by token", func() { _, _ = repo.DeviceByToken(ctx, "tok") },
			[]string{"device_token.tenant_id = 'tenant-A'", "device_token.deleted_at IS NULL", "device_token.token = 'tok'"}},
		{"unregister own", func() { _, _ = repo.DeactivateUserToken(ctx, "u1", "tok", at) },
			[]string{"UPDATE", "device_token.tenant_id = 'tenant-A'", "device_token.user_id = 'u1'", "device_token.token = 'tok'", "deleted_at"}},
		{"deactivate token", func() { _ = repo.DeactivateToken(ctx, "tok", at) },
			[]string{"UPDATE", "device_token.tenant_id = 'tenant-A'", "device_token.token = 'tok'"}},
		{"active tokens", func() { _, _ = repo.ActiveTokens(ctx, []string{"u1", "u2"}) },
			[]string{"device_token.tenant_id = 'tenant-A'", "device_token.deleted_at IS NULL", "device_token.user_id IN ('','u1','u2')"}},
		{"token elsewhere", func() { _ = repo.DeactivateTokenElsewhere(ctx, "tok", at) },
			[]string{"UPDATE", "device_token.token = 'tok'", "device_token.tenant_id <> 'tenant-A'", "device_token.deleted_at IS NULL"}},
		{"users by employee", func() { _, _ = repo.UsersByEmployeeIDs(ctx, []string{"e1"}) },
			[]string{"tenant_user.tenant_id = 'tenant-A'", "tenant_user.deleted_at IS NULL", "tenant_user.status = 'active'", "tenant_user.employee_id IN ('','e1')"}},
		{"users by roles", func() { _, _ = repo.UsersByRoles(ctx, []string{"hr"}) },
			[]string{"tenant_user.tenant_id = 'tenant-A'", "tenant_user.status = 'active'", "tenant_user.role IN ('','hr')"}},
		{"users by ids", func() { _, _ = repo.UsersByIDs(ctx, []string{"u1"}) },
			[]string{"tenant_user.tenant_id = 'tenant-A'", "tenant_user.id IN ('','u1')"}},
	}
	for _, c := range checks {
		rec.Statements()
		c.run()
		sql := rec.Joined()
		for _, want := range c.want {
			if !strings.Contains(sql, want) {
				t.Errorf("%s: SQL lacks %q:\n%s", c.name, want, sql)
			}
		}
	}

	_ = repo.CreateNotifications(ctx, []Notification{{ID: "n1", TenantID: "tenant-B", UserID: "u1", CreatedAt: at}})
	_ = repo.CreateDevice(ctx, DeviceToken{ID: "d1", TenantID: "tenant-B", UserID: "u1", LastSeenAt: at})
	if sql := rec.Joined(); strings.Contains(sql, "tenant-B") || strings.Count(sql, "'tenant-A'") < 2 {
		t.Errorf("inserts must carry the context tenant only:\n%s", sql)
	}

	// Without a tenant nothing runs.
	for name, err := range map[string]error{
		"list": func() error {
			_, _, e := repo.ListNotifications(context.Background(), ListParams{UserID: "u"})
			return e
		}(),
		"get":     func() error { _, e := repo.GetNotification(context.Background(), "u", "n"); return e }(),
		"create":  repo.CreateNotifications(context.Background(), []Notification{{ID: "n"}}),
		"markall": func() error { _, e := repo.MarkAllRead(context.Background(), "u", at); return e }(),
		"elsewh":  repo.DeactivateTokenElsewhere(context.Background(), "t", at),
		"users":   func() error { _, e := repo.UsersByRoles(context.Background(), []string{"hr"}); return e }(),
	} {
		if !errors.Is(err, tenancy.ErrNoTenant) {
			t.Errorf("%s without tenant = %v", name, err)
		}
	}
	if s := rec.Statements(); len(s) != 0 {
		t.Errorf("SQL ran without a tenant: %v", s)
	}
}
