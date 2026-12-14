package consent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/reqmeta"
)

// Service records and reads the signed-in employee's consents.
type Service struct {
	repo Repository
	now  func() time.Time
}

// NewService builds the service.
func NewService(repo Repository) *Service { return &Service{repo: repo, now: time.Now} }

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

func employeeOf(ctx context.Context) (userID, employeeID string, err error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return "", "", err
	}
	if p.EmployeeID == "" {
		return "", "", apperror.Forbidden("your account is not linked to an employee record")
	}
	return p.UserID, p.EmployeeID, nil
}

// Accept records that the caller accepted the policy version of kind. Accepting the version the
// caller already has as latest is idempotent: the existing record is returned and created is false.
func (s *Service) Accept(ctx context.Context, in AcceptConsentInput) (out ConsentOutput, created bool, err error) {
	userID, empID, err := employeeOf(ctx)
	if err != nil {
		return ConsentOutput{}, false, err
	}
	if !slices.Contains(Kinds, in.Kind) {
		return ConsentOutput{}, false, apperror.Field("kind", "must be one of: "+strings.Join(Kinds, ", "))
	}
	version := strings.TrimSpace(in.PolicyVersion)
	if version == "" {
		return ConsentOutput{}, false, apperror.Field("policyVersion", "is required")
	}
	latest, err := s.repo.Latest(ctx, empID, in.Kind)
	switch {
	case err == nil:
		if latest.PolicyVersion == version {
			return toOutput(latest), false, nil
		}
	case !errors.Is(err, database.ErrNotFound):
		return ConsentOutput{}, false, err
	}
	now := s.now().UTC()
	rec := Record{ID: uuid.NewString(), UserID: userID, EmployeeID: empID, Kind: in.Kind, PolicyVersion: version,
		AcceptedAt: now, IP: reqmeta.From(ctx).IP, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.Create(ctx, rec); err != nil {
		return ConsentOutput{}, false, err
	}
	return toOutput(rec), true, nil
}

// Mine returns the caller's latest consent per kind.
func (s *Service) Mine(ctx context.Context) (MyConsentsOutput, error) {
	_, empID, err := employeeOf(ctx)
	if err != nil {
		return MyConsentsOutput{}, err
	}
	rows, err := s.repo.ListByEmployee(ctx, empID)
	if err != nil {
		return MyConsentsOutput{}, err
	}
	seen := map[string]bool{}
	items := []ConsentOutput{}
	for _, r := range rows { // newest first: the first row of a kind is its latest
		if !seen[r.Kind] {
			seen[r.Kind] = true
			items = append(items, toOutput(r))
		}
	}
	in := pagination.Input{Page: 1, PageSize: pagination.MaxPageSize}
	return pagination.NewList(items, in, int64(len(items))), nil
}

// HasConsent reports whether the employee accepted any version of kind. It implements the consent
// port of the attendance module.
func (s *Service) HasConsent(ctx context.Context, employeeID, kind string) (bool, error) {
	_, err := s.repo.Latest(ctx, employeeID, kind)
	if errors.Is(err, database.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}
