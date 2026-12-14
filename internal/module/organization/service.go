package organization

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/geo"
	"github.com/yourorg/hr-api/internal/pagination"
)

var nowUTC = func() time.Time { return time.Now().UTC() }

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Service manages departments, positions and work locations.
type Service struct {
	departments Master[Department]
	positions   Master[Position]
	locations   Master[WorkLocation]
	audit       AuditRecorder
	now         func() time.Time
}

// NewService builds the service.
func NewService(departments Master[Department], positions Master[Position], locations Master[WorkLocation], audit AuditRecorder) *Service {
	return &Service{departments: departments, positions: positions, locations: locations, audit: audit, now: nowUTC}
}

func normCode(c string) string { return strings.ToUpper(strings.TrimSpace(c)) }

func checkCode[T any](ctx context.Context, repo Master[T], code, exceptID string) error {
	taken, err := repo.CodeTaken(ctx, code, exceptID)
	if err != nil {
		return err
	}
	if taken {
		return apperror.Conflict("code already exists")
	}
	return nil
}

func listOf[T, O any](ctx context.Context, repo Master[T], in ListMasterInput, mapFn func(T) O) (pagination.ListOutput[O], error) {
	in.Normalize()
	rows, total, err := repo.List(ctx, in.Search, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[O]{}, err
	}
	items := make([]O, 0, len(rows))
	for _, r := range rows {
		items = append(items, mapFn(r))
	}
	return pagination.NewList(items, in.Input, total), nil
}

func notFound(err error, what string) error {
	if errors.Is(err, database.ErrNotFound) {
		return apperror.NotFound(what + " not found")
	}
	return err
}

// ---- Departments ----

// ListDepartments returns a page of departments.
func (s *Service) ListDepartments(ctx context.Context, in ListMasterInput) (pagination.ListOutput[DepartmentOutput], error) {
	return listOf(ctx, s.departments, in, toDepartmentOutput)
}

// GetDepartment returns one department.
func (s *Service) GetDepartment(ctx context.Context, id string) (DepartmentOutput, error) {
	d, err := s.departments.Get(ctx, id)
	if err != nil {
		return DepartmentOutput{}, notFound(err, "department")
	}
	return toDepartmentOutput(d), nil
}

// CreateDepartment adds a department with a unique code.
func (s *Service) CreateDepartment(ctx context.Context, in CreateDepartmentInput) (DepartmentOutput, error) {
	code := normCode(in.Code)
	if err := checkCode(ctx, s.departments, code, ""); err != nil {
		return DepartmentOutput{}, err
	}
	now := s.now()
	d := Department{ID: uuid.NewString(), Code: code, Name: strings.TrimSpace(in.Name), Description: in.Description, CreatedAt: now, UpdatedAt: now}
	if err := s.departments.Create(ctx, &d, &d.TenantID); err != nil {
		return DepartmentOutput{}, err
	}
	_ = s.audit.Record(ctx, tableDepartment, d.ID, "create", toDepartmentOutput(d))
	return toDepartmentOutput(d), nil
}

// UpdateDepartment replaces a department.
func (s *Service) UpdateDepartment(ctx context.Context, id string, in UpdateDepartmentInput) (DepartmentOutput, error) {
	d, err := s.departments.Get(ctx, id)
	if err != nil {
		return DepartmentOutput{}, notFound(err, "department")
	}
	code := normCode(in.Code)
	if err := checkCode(ctx, s.departments, code, id); err != nil {
		return DepartmentOutput{}, err
	}
	d.Code, d.Name, d.Description, d.UpdatedAt = code, strings.TrimSpace(in.Name), in.Description, s.now()
	if err := s.departments.Update(ctx, id, &d); err != nil {
		return DepartmentOutput{}, notFound(err, "department")
	}
	_ = s.audit.Record(ctx, tableDepartment, d.ID, "update", toDepartmentOutput(d))
	return toDepartmentOutput(d), nil
}

// DeleteDepartment soft-deletes a department that no employee or position references.
func (s *Service) DeleteDepartment(ctx context.Context, id string) error {
	if _, err := s.departments.Get(ctx, id); err != nil {
		return notFound(err, "department")
	}
	if err := s.ensureUnused(ctx, s.departments, id, "employee", "department_id", "job_position", "department_id"); err != nil {
		return err
	}
	if err := s.departments.SoftDelete(ctx, id); err != nil {
		return notFound(err, "department")
	}
	_ = s.audit.Record(ctx, tableDepartment, id, "delete", nil)
	return nil
}

// ---- Positions ----

// ListPositions returns a page of positions.
func (s *Service) ListPositions(ctx context.Context, in ListMasterInput) (pagination.ListOutput[PositionOutput], error) {
	return listOf(ctx, s.positions, in, toPositionOutput)
}

// GetPosition returns one position.
func (s *Service) GetPosition(ctx context.Context, id string) (PositionOutput, error) {
	p, err := s.positions.Get(ctx, id)
	if err != nil {
		return PositionOutput{}, notFound(err, "position")
	}
	return toPositionOutput(p), nil
}

// CreatePosition adds a position.
func (s *Service) CreatePosition(ctx context.Context, in CreatePositionInput) (PositionOutput, error) {
	code := normCode(in.Code)
	if err := checkCode(ctx, s.positions, code, ""); err != nil {
		return PositionOutput{}, err
	}
	dept, err := s.optionalDepartment(ctx, in.DepartmentID)
	if err != nil {
		return PositionOutput{}, err
	}
	now := s.now()
	p := Position{ID: uuid.NewString(), Code: code, Name: strings.TrimSpace(in.Name), DepartmentID: dept, Description: in.Description, CreatedAt: now, UpdatedAt: now}
	if err := s.positions.Create(ctx, &p, &p.TenantID); err != nil {
		return PositionOutput{}, err
	}
	_ = s.audit.Record(ctx, tablePosition, p.ID, "create", toPositionOutput(p))
	return toPositionOutput(p), nil
}

// UpdatePosition replaces a position.
func (s *Service) UpdatePosition(ctx context.Context, id string, in UpdatePositionInput) (PositionOutput, error) {
	p, err := s.positions.Get(ctx, id)
	if err != nil {
		return PositionOutput{}, notFound(err, "position")
	}
	code := normCode(in.Code)
	if err := checkCode(ctx, s.positions, code, id); err != nil {
		return PositionOutput{}, err
	}
	dept, err := s.optionalDepartment(ctx, in.DepartmentID)
	if err != nil {
		return PositionOutput{}, err
	}
	p.Code, p.Name, p.DepartmentID, p.Description, p.UpdatedAt = code, strings.TrimSpace(in.Name), dept, in.Description, s.now()
	if err := s.positions.Update(ctx, id, &p); err != nil {
		return PositionOutput{}, notFound(err, "position")
	}
	_ = s.audit.Record(ctx, tablePosition, p.ID, "update", toPositionOutput(p))
	return toPositionOutput(p), nil
}

// DeletePosition soft-deletes a position no employee references.
func (s *Service) DeletePosition(ctx context.Context, id string) error {
	if _, err := s.positions.Get(ctx, id); err != nil {
		return notFound(err, "position")
	}
	if err := s.ensureUnused(ctx, s.positions, id, "employee", "position_id"); err != nil {
		return err
	}
	if err := s.positions.SoftDelete(ctx, id); err != nil {
		return notFound(err, "position")
	}
	_ = s.audit.Record(ctx, tablePosition, id, "delete", nil)
	return nil
}

func (s *Service) optionalDepartment(ctx context.Context, id string) (*string, error) {
	if id == "" {
		return nil, nil
	}
	if _, err := s.departments.Get(ctx, id); err != nil {
		if errors.Is(err, database.ErrNotFound) {
			return nil, apperror.Field("departmentId", "department not found")
		}
		return nil, err
	}
	return &id, nil
}

// ---- Work locations ----

// ListWorkLocations returns a page of work locations.
func (s *Service) ListWorkLocations(ctx context.Context, in ListMasterInput) (pagination.ListOutput[WorkLocationOutput], error) {
	return listOf(ctx, s.locations, in, ToWorkLocationOutput)
}

// GetWorkLocation returns one work location.
func (s *Service) GetWorkLocation(ctx context.Context, id string) (WorkLocationOutput, error) {
	w, err := s.locations.Get(ctx, id)
	if err != nil {
		return WorkLocationOutput{}, notFound(err, "work location")
	}
	return ToWorkLocationOutput(w), nil
}

// CreateWorkLocation adds a work location with its geofence.
func (s *Service) CreateWorkLocation(ctx context.Context, in CreateWorkLocationInput) (WorkLocationOutput, error) {
	code := normCode(in.Code)
	if err := checkCode(ctx, s.locations, code, ""); err != nil {
		return WorkLocationOutput{}, err
	}
	if err := validCenter(*in.Latitude, *in.Longitude); err != nil {
		return WorkLocationOutput{}, err
	}
	now := s.now()
	w := WorkLocation{ID: uuid.NewString(), CreatedAt: now}
	fillLocation(&w, code, in, now)
	if err := s.locations.Create(ctx, &w, &w.TenantID); err != nil {
		return WorkLocationOutput{}, err
	}
	_ = s.audit.Record(ctx, tableWorkLocation, w.ID, "create", ToWorkLocationOutput(w))
	return ToWorkLocationOutput(w), nil
}

// UpdateWorkLocation replaces a work location (geofence changes apply to future clock events only).
func (s *Service) UpdateWorkLocation(ctx context.Context, id string, in UpdateWorkLocationInput) (WorkLocationOutput, error) {
	w, err := s.locations.Get(ctx, id)
	if err != nil {
		return WorkLocationOutput{}, notFound(err, "work location")
	}
	code := normCode(in.Code)
	if err := checkCode(ctx, s.locations, code, id); err != nil {
		return WorkLocationOutput{}, err
	}
	if err := validCenter(*in.Latitude, *in.Longitude); err != nil {
		return WorkLocationOutput{}, err
	}
	before := ToWorkLocationOutput(w)
	fillLocation(&w, code, in, s.now())
	if err := s.locations.Update(ctx, id, &w); err != nil {
		return WorkLocationOutput{}, notFound(err, "work location")
	}
	_ = s.audit.Record(ctx, tableWorkLocation, w.ID, "update", map[string]any{"before": before, "after": ToWorkLocationOutput(w)})
	return ToWorkLocationOutput(w), nil
}

// DeleteWorkLocation soft-deletes a work location no employee is assigned to.
func (s *Service) DeleteWorkLocation(ctx context.Context, id string) error {
	if _, err := s.locations.Get(ctx, id); err != nil {
		return notFound(err, "work location")
	}
	if err := s.ensureUnused(ctx, s.locations, id, "employee_work_location", "work_location_id"); err != nil {
		return err
	}
	if err := s.locations.SoftDelete(ctx, id); err != nil {
		return notFound(err, "work location")
	}
	_ = s.audit.Record(ctx, tableWorkLocation, id, "delete", nil)
	return nil
}

func fillLocation(w *WorkLocation, code string, in CreateWorkLocationInput, now time.Time) {
	w.Code, w.Name, w.Address = code, strings.TrimSpace(in.Name), in.Address
	w.Latitude, w.Longitude, w.RadiusMeters = *in.Latitude, *in.Longitude, in.RadiusMeters
	w.IsActive = in.IsActive == nil || *in.IsActive
	w.UpdatedAt = now
}

func validCenter(lat, lng float64) error {
	if !(geo.Point{Lat: lat, Lng: lng}).Valid() {
		return apperror.Field("latitude", "geofence center must be a real coordinate (not 0,0)")
	}
	return nil
}

// ensureUnused returns Conflict when any (table, column) pair references id.
func (s *Service) ensureUnused(ctx context.Context, probe interface {
	UsedBy(ctx context.Context, table, column, id string) (int64, error)
}, id string, pairs ...string,
) error {
	for i := 0; i+1 < len(pairs); i += 2 {
		n, err := probe.UsedBy(ctx, pairs[i], pairs[i+1], id)
		if err != nil {
			return err
		}
		if n > 0 {
			return apperror.Conflict("cannot delete: still used by " + strings.ReplaceAll(pairs[i], "_", " ") + " records")
		}
	}
	return nil
}
