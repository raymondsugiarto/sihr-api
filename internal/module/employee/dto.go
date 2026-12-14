package employee

import (
	"time"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// EmergencyContactInput is the emergency contact of an employee.
type EmergencyContactInput struct {
	Name     string `json:"name"     validate:"omitempty,max=255"`
	Phone    string `json:"phone"    validate:"omitempty,max=50"`
	Relation string `json:"relation" validate:"omitempty,max=100"`
}

// CreateEmployeeInput is POST /employees (and the full body of PUT /employees/:id).
type CreateEmployeeInput struct {
	EmployeeNumber        string                `json:"employeeNumber"        validate:"required,min=1,max=50"`
	FullName              string                `json:"fullName"              validate:"required,min=2,max=255"`
	Email                 string                `json:"email"                 validate:"omitempty,email,max=255"`
	Phone                 string                `json:"phone"                 validate:"omitempty,max=50"`
	Gender                string                `json:"gender"                validate:"omitempty,oneof=male female other undisclosed"`
	BirthDate             string                `json:"birthDate"             validate:"omitempty,date"`
	Address               string                `json:"address"               validate:"omitempty,max=2000"`
	EmergencyContact      EmergencyContactInput `json:"emergencyContact"`
	DepartmentID          string                `json:"departmentId"          validate:"omitempty,uuid"`
	PositionID            string                `json:"positionId"            validate:"omitempty,uuid"`
	ManagerID             string                `json:"managerId"             validate:"omitempty,uuid"`
	WorkLocationIDs       []string              `json:"workLocationIds"       validate:"omitempty,max=20,unique,dive,uuid"`
	PrimaryWorkLocationID string                `json:"primaryWorkLocationId" validate:"omitempty,uuid"`
	JoinDate              string                `json:"joinDate"              validate:"required,date"`
	EmploymentType        string                `json:"employmentType"        validate:"required,oneof=permanent contract part_time"`
	Status                Status                `json:"status"                validate:"omitempty,oneof=active inactive terminated"`
	TerminationDate       string                `json:"terminationDate"       validate:"omitempty,date"`
}

// UpdateEmployeeInput is PUT /employees/:id (full replace).
type UpdateEmployeeInput = CreateEmployeeInput

// UpdateMyProfileInput is PATCH /me/profile: the limited self-service fields (FR-2.5).
type UpdateMyProfileInput struct {
	Phone   *string `json:"phone"   validate:"omitempty,max=50"`
	Address *string `json:"address" validate:"omitempty,max=2000"`
}

// ListEmployeesInput is GET /employees.
type ListEmployeesInput struct {
	pagination.Input
	Search         string `query:"search"         validate:"omitempty,max=100"`
	DepartmentID   string `query:"departmentId"   validate:"omitempty,uuid"`
	PositionID     string `query:"positionId"     validate:"omitempty,uuid"`
	WorkLocationID string `query:"workLocationId" validate:"omitempty,uuid"`
	ManagerID      string `query:"managerId"      validate:"omitempty,uuid"`
	Status         string `query:"status"         validate:"omitempty,oneof=active inactive terminated"`
	EmploymentType string `query:"employmentType" validate:"omitempty,oneof=permanent contract part_time"`
	View           string `query:"view"           validate:"omitempty,oneof=detail"`
}

// GetEmployeeInput is the query of GET /employees/:id.
type GetEmployeeInput struct {
	View string `query:"view" validate:"omitempty,oneof=detail"`
}

// InviteEmployeeInput is POST /employees/:id/invite.
type InviteEmployeeInput struct {
	Role string `json:"role" validate:"omitempty,oneof=tenant_admin hr manager employee"`
}

// DeactivateEmployeeInput is POST /employees/:id/deactivate.
type DeactivateEmployeeInput struct {
	// Terminate also sets the employee status to terminated (with terminationDate, default today).
	Terminate       bool   `json:"terminate"`
	TerminationDate string `json:"terminationDate" validate:"omitempty,date"`
}

// UploadDocumentInput is the form part of POST /employees/:id/documents.
type UploadDocumentInput struct {
	DocumentType string `form:"documentType" validate:"required,oneof=id_card contract other"`
}

// EmergencyContactOutput is the emergency contact.
type EmergencyContactOutput struct {
	Name     string `json:"name"`
	Phone    string `json:"phone"`
	Relation string `json:"relation"`
}

// EmployeeOutput is an employee.
type EmployeeOutput struct {
	ID                    string                 `json:"id"`
	EmployeeNumber        string                 `json:"employeeNumber"`
	FullName              string                 `json:"fullName"`
	Email                 string                 `json:"email"`
	Phone                 string                 `json:"phone"`
	HasPhoto              bool                   `json:"hasPhoto"`
	Gender                string                 `json:"gender"`
	BirthDate             civil.Date             `json:"birthDate"`
	Address               string                 `json:"address"`
	EmergencyContact      EmergencyContactOutput `json:"emergencyContact"`
	DepartmentID          *string                `json:"departmentId"`
	PositionID            *string                `json:"positionId"`
	ManagerID             *string                `json:"managerId"`
	WorkLocationIDs       []string               `json:"workLocationIds"`
	PrimaryWorkLocationID *string                `json:"primaryWorkLocationId"`
	JoinDate              civil.Date             `json:"joinDate"`
	EmploymentType        string                 `json:"employmentType"`
	Status                Status                 `json:"status"`
	TerminationDate       civil.Date             `json:"terminationDate"`
	CreatedAt             time.Time              `json:"createdAt"`
	UpdatedAt             time.Time              `json:"updatedAt"`
}

func toEmployeeOutput(e Employee, links []WorkLocationLink) EmployeeOutput {
	out := EmployeeOutput{
		ID: e.ID, EmployeeNumber: e.EmployeeNumber, FullName: e.FullName, Email: e.Email, Phone: e.Phone,
		HasPhoto: e.PhotoKey != "", Gender: e.Gender, BirthDate: e.BirthDate, Address: e.Address,
		EmergencyContact: EmergencyContactOutput{Name: e.EmergencyContactName, Phone: e.EmergencyContactPhone, Relation: e.EmergencyContactRelation},
		DepartmentID:     e.DepartmentID, PositionID: e.PositionID, ManagerID: e.ManagerID, WorkLocationIDs: []string{},
		JoinDate: e.JoinDate, EmploymentType: e.EmploymentType, Status: e.Status, TerminationDate: e.TerminationDate,
		CreatedAt: e.CreatedAt.UTC(), UpdatedAt: e.UpdatedAt.UTC(),
	}
	for _, l := range links {
		out.WorkLocationIDs = append(out.WorkLocationIDs, l.WorkLocationID)
		if l.IsPrimary {
			id := l.WorkLocationID
			out.PrimaryWorkLocationID = &id
		}
	}
	return out
}

// RefOutput names a related record in the detail view.
type RefOutput struct {
	ID   string `json:"id"`
	Code string `json:"code,omitempty"`
	Name string `json:"name"`
}

// EmployeeDetailOutput is ?view=detail: the employee with related names and account state.
type EmployeeDetailOutput struct {
	EmployeeOutput
	Department    *RefOutput  `json:"department"`
	Position      *RefOutput  `json:"position"`
	Manager       *RefOutput  `json:"manager"`
	WorkLocations []RefOutput `json:"workLocations"`
	Account       *AccountRef `json:"account"`
}

// AccountRef is the login account state of an employee.
type AccountRef struct {
	UserID string `json:"userId"`
	Role   string `json:"role"`
	Status string `json:"status"`
}

// MyProfileOutput is GET /me/profile.
type MyProfileOutput = EmployeeDetailOutput

// DocumentOutput is an employee document's metadata.
type DocumentOutput struct {
	ID           string    `json:"id"`
	EmployeeID   string    `json:"employeeId"`
	DocumentType string    `json:"documentType"`
	FileName     string    `json:"fileName"`
	ContentType  string    `json:"contentType"`
	SizeBytes    int64     `json:"sizeBytes"`
	UploadedBy   string    `json:"uploadedBy"`
	CreatedAt    time.Time `json:"createdAt"`
}

func toDocumentOutput(d Document) DocumentOutput {
	return DocumentOutput{ID: d.ID, EmployeeID: d.EmployeeID, DocumentType: d.DocumentType, FileName: d.FileName,
		ContentType: d.ContentType, SizeBytes: d.SizeBytes, UploadedBy: d.UploadedBy, CreatedAt: d.CreatedAt.UTC()}
}

// ImportOutput summarises a CSV import.
type ImportOutput struct {
	Created int `json:"created"`
	Updated int `json:"updated"`
	Total   int `json:"total"`
}
