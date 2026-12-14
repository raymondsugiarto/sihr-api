package organization

import (
	"context"

	"github.com/yourorg/hr-api/internal/geo"
)

// Lookup maps master-data codes and IDs of one tenant, for CSV import/export and detail views.
type Lookup struct {
	Departments   map[string]Department   // by id
	Positions     map[string]Position     // by id
	WorkLocations map[string]WorkLocation // by id
	DeptByCode    map[string]string       // code -> id
	PosByCode     map[string]string
	LocByCode     map[string]string
}

// Lookup loads every department, position and work location of the caller's tenant.
func (s *Service) Lookup(ctx context.Context) (Lookup, error) {
	l := Lookup{
		Departments: map[string]Department{}, Positions: map[string]Position{}, WorkLocations: map[string]WorkLocation{},
		DeptByCode: map[string]string{}, PosByCode: map[string]string{}, LocByCode: map[string]string{},
	}
	ds, err := s.departments.All(ctx)
	if err != nil {
		return l, err
	}
	for _, d := range ds {
		l.Departments[d.ID], l.DeptByCode[d.Code] = d, d.ID
	}
	ps, err := s.positions.All(ctx)
	if err != nil {
		return l, err
	}
	for _, p := range ps {
		l.Positions[p.ID], l.PosByCode[p.Code] = p, p.ID
	}
	ws, err := s.locations.All(ctx)
	if err != nil {
		return l, err
	}
	for _, w := range ws {
		l.WorkLocations[w.ID], l.LocByCode[w.Code] = w, w.ID
	}
	return l, nil
}

// DepartmentExists, PositionExists and WorkLocationsExist validate references (employee module).
func (s *Service) DepartmentExists(ctx context.Context, id string) (bool, error) {
	rows, err := s.departments.ByIDs(ctx, []string{id})
	return len(rows) == 1, err
}

// PositionExists reports whether id is a live position of the caller's tenant.
func (s *Service) PositionExists(ctx context.Context, id string) (bool, error) {
	rows, err := s.positions.ByIDs(ctx, []string{id})
	return len(rows) == 1, err
}

// WorkLocationsExist reports whether every id is a live work location of the caller's tenant.
func (s *Service) WorkLocationsExist(ctx context.Context, ids []string) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	rows, err := s.locations.ByIDs(ctx, ids)
	return len(rows) == len(ids), err
}

// Fences returns the active geofences among ids, plus the locations by id (attendance).
func (s *Service) Fences(ctx context.Context, ids []string) ([]geo.Fence, map[string]WorkLocation, error) {
	rows, err := s.locations.ByIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]WorkLocation, len(rows))
	fences := make([]geo.Fence, 0, len(rows))
	for _, w := range rows {
		byID[w.ID] = w
		if w.IsActive {
			fences = append(fences, geo.Fence{ID: w.ID, Center: geo.Point{Lat: w.Latitude, Lng: w.Longitude}, RadiusMeters: float64(w.RadiusMeters)})
		}
	}
	return fences, byID, nil
}
