// Package employee is employee information (FR-2.1 – FR-2.8): personal and employment data,
// work-location assignment, CSV import/export, self-service profile, invite/deactivate,
// documents and the audit trail of profile changes.
package employee

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
)

// Status of an employee.
type Status string

// Employee statuses.
const (
	StatusActive     Status = "active"
	StatusInactive   Status = "inactive"
	StatusTerminated Status = "terminated"
)

// Employment types.
const (
	TypePermanent = "permanent"
	TypeContract  = "contract"
	TypePartTime  = "part_time"
)

// Employee is one employee record.
type Employee struct {
	ID                       string
	TenantID                 string
	EmployeeNumber           string
	FullName                 string
	Email                    string
	Phone                    string
	PhotoKey                 string
	Gender                   string
	BirthDate                civil.Date
	Address                  string
	EmergencyContactName     string
	EmergencyContactPhone    string
	EmergencyContactRelation string
	DepartmentID             *string
	PositionID               *string
	ManagerID                *string
	JoinDate                 civil.Date
	EmploymentType           string
	Status                   Status
	TerminationDate          civil.Date
	CreatedAt                time.Time
	UpdatedAt                time.Time
	DeletedAt                *time.Time
}

// WorkLocationLink is an employee_work_location row.
type WorkLocationLink struct {
	ID             string
	TenantID       string
	EmployeeID     string
	WorkLocationID string
	IsPrimary      bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      *time.Time
}

// Document is an employee_document row; the file itself lives in object storage.
type Document struct {
	ID           string
	TenantID     string
	EmployeeID   string
	DocumentType string
	FileName     string
	StorageKey   string
	ContentType  string
	SizeBytes    int64
	UploadedBy   string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	DeletedAt    *time.Time
}

const (
	tableEmployee = "employee"
	tableLink     = "employee_work_location"
	tableDocument = "employee_document"
)

// Brief is the employee summary other modules use (roster, attendance, notifications).
type Brief struct {
	ID              string
	EmployeeNumber  string
	FullName        string
	Status          Status
	ManagerID       string
	DepartmentID    string
	WorkLocationIDs []string
	JoinDate        civil.Date
}

func strOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func ptrOf(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// profile is the audited view of an employee: field name -> value.
func (e Employee) profile() map[string]any {
	return map[string]any{
		"employeeNumber": e.EmployeeNumber, "fullName": e.FullName, "email": e.Email, "phone": e.Phone,
		"photo": e.PhotoKey != "", "gender": e.Gender, "birthDate": e.BirthDate.String(), "address": e.Address,
		"emergencyContactName": e.EmergencyContactName, "emergencyContactPhone": e.EmergencyContactPhone,
		"emergencyContactRelation": e.EmergencyContactRelation, "departmentId": strOf(e.DepartmentID),
		"positionId": strOf(e.PositionID), "managerId": strOf(e.ManagerID), "joinDate": e.JoinDate.String(),
		"employmentType": e.EmploymentType, "status": string(e.Status), "terminationDate": e.TerminationDate.String(),
	}
}
