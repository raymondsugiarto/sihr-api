package organization

import (
	"time"

	"github.com/yourorg/hr-api/internal/pagination"
)

// ListMasterInput is the list query of every master-data resource.
type ListMasterInput struct {
	pagination.Input
	Search string `query:"search" validate:"omitempty,max=100"`
}

// CreateDepartmentInput is POST /departments (and the full body of PUT /departments/:id).
type CreateDepartmentInput struct {
	Code        string `json:"code"        validate:"required,min=1,max=50,alphanum"`
	Name        string `json:"name"        validate:"required,min=1,max=255"`
	Description string `json:"description" validate:"omitempty,max=2000"`
}

// UpdateDepartmentInput is PUT /departments/:id.
type UpdateDepartmentInput = CreateDepartmentInput

// DepartmentOutput is a department.
type DepartmentOutput struct {
	ID          string    `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func toDepartmentOutput(d Department) DepartmentOutput {
	return DepartmentOutput{ID: d.ID, Code: d.Code, Name: d.Name, Description: d.Description, CreatedAt: d.CreatedAt.UTC(), UpdatedAt: d.UpdatedAt.UTC()}
}

// CreatePositionInput is POST /positions (and the full body of PUT /positions/:id).
type CreatePositionInput struct {
	Code         string `json:"code"         validate:"required,min=1,max=50,alphanum"`
	Name         string `json:"name"         validate:"required,min=1,max=255"`
	DepartmentID string `json:"departmentId" validate:"omitempty,uuid"`
	Description  string `json:"description"  validate:"omitempty,max=2000"`
}

// UpdatePositionInput is PUT /positions/:id.
type UpdatePositionInput = CreatePositionInput

// PositionOutput is a job position.
type PositionOutput struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	Name         string    `json:"name"`
	DepartmentID *string   `json:"departmentId"`
	Description  string    `json:"description"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

func toPositionOutput(p Position) PositionOutput {
	return PositionOutput{ID: p.ID, Code: p.Code, Name: p.Name, DepartmentID: p.DepartmentID, Description: p.Description,
		CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC()}
}

// CreateWorkLocationInput is POST /work-locations (and the full body of PUT /work-locations/:id).
type CreateWorkLocationInput struct {
	Code         string   `json:"code"         validate:"required,min=1,max=50,alphanum"`
	Name         string   `json:"name"         validate:"required,min=1,max=255"`
	Address      string   `json:"address"      validate:"omitempty,max=2000"`
	Latitude     *float64 `json:"latitude"     validate:"required,gte=-90,lte=90"`
	Longitude    *float64 `json:"longitude"    validate:"required,gte=-180,lte=180"`
	RadiusMeters int      `json:"radiusMeters" validate:"required,min=10,max=100000"`
	IsActive     *bool    `json:"isActive"`
}

// UpdateWorkLocationInput is PUT /work-locations/:id.
type UpdateWorkLocationInput = CreateWorkLocationInput

// WorkLocationOutput is a work location with its geofence.
type WorkLocationOutput struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	Name         string    `json:"name"`
	Address      string    `json:"address"`
	Latitude     float64   `json:"latitude"`
	Longitude    float64   `json:"longitude"`
	RadiusMeters int       `json:"radiusMeters"`
	IsActive     bool      `json:"isActive"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// ToWorkLocationOutput maps a work location (also used by the attendance map view).
func ToWorkLocationOutput(w WorkLocation) WorkLocationOutput {
	return WorkLocationOutput{ID: w.ID, Code: w.Code, Name: w.Name, Address: w.Address, Latitude: w.Latitude,
		Longitude: w.Longitude, RadiusMeters: w.RadiusMeters, IsActive: w.IsActive, CreatedAt: w.CreatedAt.UTC(), UpdatedAt: w.UpdatedAt.UTC()}
}
