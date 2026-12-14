package attendance

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type fakeConsents struct {
	given map[string]bool
	err   error
}

func (f fakeConsents) HasConsent(_ context.Context, employeeID, kind string) (bool, error) {
	return f.given[employeeID+"/"+kind], f.err
}

func TestClockRequiresLocationConsentOnlyWhenConfigured(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	in := ClockInput{Latitude: f64(-6.2002), Longitude: f64(106.8), AccuracyMeters: 15}
	tests := []struct {
		name     string
		require  bool
		consents ConsentChecker
		wantCode apperror.Code // empty = allowed
		wantErr  bool
	}{
		{"flag off, no record: allowed", false, fakeConsents{}, "", false},
		{"flag off, no checker: allowed", false, nil, "", false},
		{"flag on, consent given: allowed", true, fakeConsents{given: map[string]bool{"emp/location": true}}, "", false},
		{"flag on, no consent: refused with a clear code", true, fakeConsents{}, CodeLocationConsentRequired, false},
		{"flag on, consent of someone else only", true, fakeConsents{given: map[string]bool{"boss/location": true}}, CodeLocationConsentRequired, false},
		{"flag on, lookup fails: error, never silently allowed", true, fakeConsents{err: errors.New("db down")}, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _ := newSvc(now)
			svc.requireConsent, svc.consents = tc.require, tc.consents
			_, err := svc.ClockIn(as("emp", tenancy.RoleEmployee), in)
			var ae *apperror.Error
			switch {
			case tc.wantCode != "":
				if !errors.As(err, &ae) || ae.Code != tc.wantCode || ae.Status != http.StatusForbidden || ae.Message == "" {
					t.Fatalf("err = %v, want 403 %s", err, tc.wantCode)
				}
			case tc.wantErr:
				if err == nil || errors.As(err, &ae) {
					t.Fatalf("err = %v, want an internal error", err)
				}
			default:
				if err != nil {
					t.Fatalf("clock-in refused: %v", err)
				}
			}
		})
	}
}
