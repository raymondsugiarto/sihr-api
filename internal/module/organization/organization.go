// Package organization holds the tenant master data (FR-2.4): departments, job positions and work
// locations. A work location carries the circular geofence used by GPS attendance (FR-3.2).
package organization

import "time"

// Department is a department of the tenant.
type Department struct {
	ID          string
	TenantID    string
	Code        string
	Name        string
	Description string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time
}

// Position is a job position (stored in job_position).
type Position struct {
	ID           string
	TenantID     string
	Code         string
	Name         string
	DepartmentID *string
	Description  string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

// WorkLocation is a branch / site with a geofence (center + radius in meters).
type WorkLocation struct {
	ID           string
	TenantID     string
	Code         string
	Name         string
	Address      string
	Latitude     float64
	Longitude    float64
	RadiusMeters int
	IsActive     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

const (
	tableDepartment   = "department"
	tablePosition     = "job_position"
	tableWorkLocation = "work_location"
)
