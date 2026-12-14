package approval

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/leave"
	"github.com/yourorg/hr-api/internal/module/overtime"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type fakeLeave struct {
	items []leave.RequestOutput
	total int64
	err   error
}

func (f *fakeLeave) Inbox(_ context.Context, in leave.ListRequestsInput) (pagination.ListOutput[leave.RequestOutput], error) {
	if f.err != nil {
		return pagination.ListOutput[leave.RequestOutput]{}, f.err
	}
	return pagination.NewList(clip(f.items, in.Input), in.Input, f.total), nil
}

type fakeOT struct {
	items []overtime.RequestOutput
	total int64
}

func (f *fakeOT) Inbox(_ context.Context, in overtime.ListRequestsInput) (pagination.ListOutput[overtime.RequestOutput], error) {
	return pagination.NewList(clip(f.items, in.Input), in.Input, f.total), nil
}

type fakeAtt struct {
	events      []attendance.EventOutput
	eventTotal  int64
	corrections []attendance.CorrectionOutput
	corrTotal   int64
	statuses    []string
}

func (f *fakeAtt) ListEvents(_ context.Context, in attendance.ListEventsInput) (pagination.ListOutput[attendance.EventOutput], error) {
	f.statuses = append(f.statuses, in.Status)
	return pagination.NewList(clip(f.events, in.Input), in.Input, f.eventTotal), nil
}

func (f *fakeAtt) ListCorrections(_ context.Context, in attendance.ListCorrectionsInput) (pagination.ListOutput[attendance.CorrectionOutput], error) {
	f.statuses = append(f.statuses, in.Status)
	return pagination.NewList(clip(f.corrections, in.Input), in.Input, f.corrTotal), nil
}

// clip mimics a source: the first page of its own list.
func clip[T any](items []T, in pagination.Input) []T {
	in.Normalize()
	start := min(in.Offset(), len(items))
	end := min(start+in.PageSize, len(items))
	return items[start:end]
}

func hrCtx() context.Context {
	return tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, TenantID: "t1", UserID: "u1", Role: tenancy.RoleHR})
}

func t0(h int) time.Time { return time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC) }

func TestInboxMergesOldestFirstWithExactTotals(t *testing.T) {
	l := &fakeLeave{items: []leave.RequestOutput{{ID: "l1", CreatedAt: t0(9)}, {ID: "l2", CreatedAt: t0(15)}}, total: 2}
	o := &fakeOT{items: []overtime.RequestOutput{{ID: "o1", CreatedAt: t0(11)}}, total: 1}
	a := &fakeAtt{
		events:      []attendance.EventOutput{{ID: "e1", ServerReceivedAt: t0(8)}},
		eventTotal:  1,
		corrections: []attendance.CorrectionOutput{{ID: "c1", RequestedAt: t0(20)}},
		corrTotal:   1,
	}
	svc := NewService(l, o, a)

	out, err := svc.Inbox(hrCtx(), InboxInput{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Pagination.TotalItems != 5 {
		t.Fatalf("total = %d, want 5", out.Pagination.TotalItems)
	}
	want := []string{"e1", "l1", "o1", "l2", "c1"}
	if len(out.Items) != len(want) {
		t.Fatalf("items = %d, want %d", len(out.Items), len(want))
	}
	for i, id := range want {
		if out.Items[i].ID != id {
			t.Fatalf("item %d = %s, want %s", i, out.Items[i].ID, id)
		}
	}
	for _, s := range a.statuses {
		if s != "pending" {
			t.Fatalf("attendance sources must be asked for pending items, got %q", s)
		}
	}
}

func TestInboxPagesTheMergedList(t *testing.T) {
	l := &fakeLeave{items: []leave.RequestOutput{{ID: "l1", CreatedAt: t0(9)}, {ID: "l2", CreatedAt: t0(10)}, {ID: "l3", CreatedAt: t0(11)}}, total: 3}
	svc := NewService(l, &fakeOT{}, &fakeAtt{})

	out, err := svc.Inbox(hrCtx(), InboxInput{Input: pagination.Input{Page: 2, PageSize: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].ID != "l3" {
		t.Fatalf("page 2 = %+v, want only l3", out.Items)
	}
	if out.Pagination.TotalItems != 3 {
		t.Fatalf("total = %d, want 3", out.Pagination.TotalItems)
	}
}

func TestInboxKindFilterUsesOnlyThatSource(t *testing.T) {
	a := &fakeAtt{corrections: []attendance.CorrectionOutput{{ID: "c1", RequestedAt: t0(9)}}, corrTotal: 1}
	svc := NewService(&fakeLeave{total: 7}, &fakeOT{total: 7}, a)

	out, err := svc.Inbox(hrCtx(), InboxInput{Kind: KindAttendanceCorrect})
	if err != nil {
		t.Fatal(err)
	}
	if out.Pagination.TotalItems != 1 || out.Items[0].Kind != KindAttendanceCorrect {
		t.Fatalf("kind filter returned %+v", out)
	}
}

func TestInboxRejectsDeepMergedPages(t *testing.T) {
	svc := NewService(&fakeLeave{}, &fakeOT{}, &fakeAtt{})
	_, err := svc.Inbox(hrCtx(), InboxInput{Input: pagination.Input{Page: 6, PageSize: 20}})
	var ae *apperror.Error
	if !errors.As(err, &ae) {
		t.Fatalf("want apperror, got %v", err)
	}
}

func TestInboxForbiddenForEmployees(t *testing.T) {
	ctx := tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, TenantID: "t1", UserID: "u2", Role: tenancy.RoleEmployee})
	svc := NewService(&fakeLeave{}, &fakeOT{}, &fakeAtt{})
	if _, err := svc.Inbox(ctx, InboxInput{}); err == nil {
		t.Fatal("employee must not read the approval inbox")
	}
}

func TestInboxPropagatesSourceErrors(t *testing.T) {
	boom := errors.New("boom")
	svc := NewService(&fakeLeave{err: boom}, &fakeOT{}, &fakeAtt{})
	if _, err := svc.Inbox(hrCtx(), InboxInput{}); !errors.Is(err, boom) {
		t.Fatalf("want source error, got %v", err)
	}
}

func TestCountsUsesSourceTotalsAndPendingFilter(t *testing.T) {
	a := &fakeAtt{eventTotal: 4, corrTotal: 3}
	svc := NewService(&fakeLeave{total: 2}, &fakeOT{total: 1}, a)
	got, err := svc.Counts(hrCtx())
	if err != nil {
		t.Fatal(err)
	}
	want := CountsOutput{Leave: 2, Overtime: 1, AttendanceEvents: 4, AttendanceCorrections: 3, Total: 10}
	if got != want {
		t.Errorf("counts = %+v, want %+v", got, want)
	}
	if len(a.statuses) != 2 || a.statuses[0] != "pending" || a.statuses[1] != "pending" {
		t.Errorf("attendance sources must be asked for pending items only: %v", a.statuses)
	}
}

func TestCountsForbiddenForEmployeesAndPropagatesErrors(t *testing.T) {
	emp := tenancy.WithPrincipal(context.Background(), tenancy.Principal{Portal: tenancy.PortalMerchant, TenantID: "t1", UserID: "u2", Role: tenancy.RoleEmployee})
	if _, err := NewService(&fakeLeave{}, &fakeOT{}, &fakeAtt{}).Counts(emp); err == nil {
		t.Fatal("employee must not read approval counts")
	}
	if _, err := NewService(&fakeLeave{}, &fakeOT{}, &fakeAtt{}).Counts(context.Background()); err == nil {
		t.Fatal("no principal must fail")
	}
	boom := errors.New("boom")
	if _, err := NewService(&fakeLeave{err: boom}, &fakeOT{}, &fakeAtt{}).Counts(hrCtx()); !errors.Is(err, boom) {
		t.Fatalf("want source error, got %v", err)
	}
}
