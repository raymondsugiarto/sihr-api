package employee

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/module/audit"
	"github.com/yourorg/hr-api/internal/module/auth"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/pagination"
	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Transactor runs a use case in one transaction.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// OrgDirectory is what the employee module needs from organization (master data).
type OrgDirectory interface {
	Lookup(ctx context.Context) (organization.Lookup, error)
	DepartmentExists(ctx context.Context, id string) (bool, error)
	PositionExists(ctx context.Context, id string) (bool, error)
	WorkLocationsExist(ctx context.Context, ids []string) (bool, error)
}

// Capacity enforces the plan's employee cap (tenant module).
type Capacity interface {
	EnsureEmployeeCapacity(ctx context.Context, additional int) error
}

// Accounts manages the login account of an employee (auth module).
type Accounts interface {
	InviteForEmployee(ctx context.Context, employeeID, email, fullName string, role tenancy.Role) (auth.InviteOutput, error)
	DisableForEmployee(ctx context.Context, employeeID string) error
	AccountForEmployee(ctx context.Context, employeeID string) (auth.UserOutput, bool, error)
}

// AuditRecorder writes the tenant audit trail.
type AuditRecorder interface {
	Record(ctx context.Context, entityType, entityID, action string, changes any) error
}

// Service holds the employee business rules.
type Service struct {
	repo      Repository
	tx        Transactor
	org       OrgDirectory
	capacity  Capacity
	accounts  Accounts
	audit     AuditRecorder
	files     storage.Storage
	maxRows   int
	maxUpload int64
	now       func() time.Time
}

// Config is the employee module configuration.
type Config struct {
	ImportMaxRows  int
	MaxUploadBytes int64
}

// NewService builds the service.
func NewService(repo Repository, tx Transactor, org OrgDirectory, capacity Capacity, accounts Accounts,
	audit AuditRecorder, files storage.Storage, cfg Config,
) *Service {
	return &Service{repo: repo, tx: tx, org: org, capacity: capacity, accounts: accounts, audit: audit, files: files,
		maxRows: cfg.ImportMaxRows, maxUpload: cfg.MaxUploadBytes, now: time.Now}
}

// WithClock overrides the clock (tests).
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

var errNotFound = apperror.NotFound("employee not found")

// ---- Read ----

// List returns a page of employees. Managers only see their direct reports.
func (s *Service) List(ctx context.Context, in ListEmployeesInput) (pagination.ListOutput[any], error) {
	in.Normalize()
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return pagination.ListOutput[any]{}, err
	}
	params := ListParams{Search: in.Search, DepartmentID: in.DepartmentID, PositionID: in.PositionID, WorkLocationID: in.WorkLocationID,
		ManagerID: in.ManagerID, Status: Status(in.Status), EmploymentType: in.EmploymentType, Offset: in.Offset(), Limit: in.PageSize}
	if !p.IsHRLike() {
		if p.EmployeeID == "" {
			return pagination.NewList([]any{}, in.Input, 0), nil
		}
		params.ManagerID = p.EmployeeID
	}
	rows, total, err := s.repo.List(ctx, params)
	if err != nil {
		return pagination.ListOutput[any]{}, err
	}
	items, err := s.outputs(ctx, rows, in.View == "detail")
	if err != nil {
		return pagination.ListOutput[any]{}, err
	}
	return pagination.NewList(items, in.Input, total), nil
}

// Get returns one employee (?view=detail adds related names and account state).
func (s *Service) Get(ctx context.Context, id string, in GetEmployeeInput) (any, error) {
	e, err := s.visible(ctx, id)
	if err != nil {
		return nil, err
	}
	items, err := s.outputs(ctx, []Employee{e}, in.View == "detail")
	if err != nil {
		return nil, err
	}
	return items[0], nil
}

// visible loads id if the caller may see it: HR/admin any, managers their reports, everyone themself.
func (s *Service) visible(ctx context.Context, id string) (Employee, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return Employee{}, err
	}
	e, err := s.repo.Get(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return Employee{}, errNotFound
	}
	if err != nil {
		return Employee{}, err
	}
	if p.IsHRLike() || (p.EmployeeID != "" && (e.ID == p.EmployeeID || strOf(e.ManagerID) == p.EmployeeID)) {
		return e, nil
	}
	return Employee{}, errNotFound
}

func (s *Service) outputs(ctx context.Context, rows []Employee, detail bool) ([]any, error) {
	ids := make([]string, len(rows))
	for i, e := range rows {
		ids[i] = e.ID
	}
	links, err := s.repo.Links(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(rows))
	if !detail {
		for _, e := range rows {
			out = append(out, toEmployeeOutput(e, links[e.ID]))
		}
		return out, nil
	}
	lk, err := s.org.Lookup(ctx)
	if err != nil {
		return nil, err
	}
	managers := map[string]Employee{}
	for _, e := range rows {
		if m := strOf(e.ManagerID); m != "" {
			if _, ok := managers[m]; !ok {
				if me, err := s.repo.Get(ctx, m); err == nil {
					managers[m] = me
				}
			}
		}
	}
	for _, e := range rows {
		d := EmployeeDetailOutput{EmployeeOutput: toEmployeeOutput(e, links[e.ID]), WorkLocations: []RefOutput{}}
		if dep, ok := lk.Departments[strOf(e.DepartmentID)]; ok {
			d.Department = &RefOutput{ID: dep.ID, Code: dep.Code, Name: dep.Name}
		}
		if pos, ok := lk.Positions[strOf(e.PositionID)]; ok {
			d.Position = &RefOutput{ID: pos.ID, Code: pos.Code, Name: pos.Name}
		}
		if m, ok := managers[strOf(e.ManagerID)]; ok {
			d.Manager = &RefOutput{ID: m.ID, Code: m.EmployeeNumber, Name: m.FullName}
		}
		for _, l := range links[e.ID] {
			if w, ok := lk.WorkLocations[l.WorkLocationID]; ok {
				d.WorkLocations = append(d.WorkLocations, RefOutput{ID: w.ID, Code: w.Code, Name: w.Name})
			}
		}
		if acc, ok, err := s.accounts.AccountForEmployee(ctx, e.ID); err == nil && ok {
			d.Account = &AccountRef{UserID: acc.ID, Role: string(acc.Role), Status: string(acc.Status)}
		}
		out = append(out, d)
	}
	return out, nil
}

// ---- Write ----

// Create adds an employee, enforcing uniqueness, references and the plan's employee cap.
func (s *Service) Create(ctx context.Context, in CreateEmployeeInput) (EmployeeOutput, error) {
	var out EmployeeOutput
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		now := s.now().UTC()
		e := Employee{ID: uuid.NewString(), CreatedAt: now}
		if err := s.apply(ctx, &e, in, now); err != nil {
			return err
		}
		if e.Status != StatusTerminated {
			if err := s.capacity.EnsureEmployeeCapacity(ctx, 1); err != nil {
				return err
			}
		}
		if err := s.repo.Create(ctx, e); err != nil {
			return err
		}
		links, err := s.setLinks(ctx, e.ID, in, now)
		if err != nil {
			return err
		}
		out = toEmployeeOutput(e, links)
		_ = s.audit.Record(ctx, tableEmployee, e.ID, "create", e.profile())
		return nil
	})
	return out, err
}

// Update replaces an employee. Terminating an employee revokes their account access (FR-2.6).
func (s *Service) Update(ctx context.Context, id string, in UpdateEmployeeInput) (EmployeeOutput, error) {
	var out EmployeeOutput
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		e, err := s.repo.Get(ctx, id)
		if errors.Is(err, database.ErrNotFound) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		before := e
		now := s.now().UTC()
		if err := s.apply(ctx, &e, in, now); err != nil {
			return err
		}
		if before.Status == StatusTerminated && e.Status != StatusTerminated {
			if err := s.capacity.EnsureEmployeeCapacity(ctx, 1); err != nil {
				return err
			}
		}
		if err := s.repo.Update(ctx, e); err != nil {
			return err
		}
		links, err := s.setLinks(ctx, e.ID, in, now)
		if err != nil {
			return err
		}
		if e.Status == StatusTerminated && before.Status != StatusTerminated {
			if err := s.accounts.DisableForEmployee(ctx, e.ID); err != nil {
				return err
			}
		}
		if diff := audit.Diff(before.profile(), e.profile()); len(diff) > 0 {
			_ = s.audit.Record(ctx, tableEmployee, e.ID, "update", diff)
		}
		out = toEmployeeOutput(e, links)
		return nil
	})
	return out, err
}

// apply validates in against the tenant's data and copies it onto e.
func (s *Service) apply(ctx context.Context, e *Employee, in CreateEmployeeInput, now time.Time) error {
	number := strings.TrimSpace(in.EmployeeNumber)
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if taken, err := s.repo.NumberTaken(ctx, number, e.ID); err != nil {
		return err
	} else if taken {
		return apperror.Conflict("employee number already exists")
	}
	if email != "" {
		if taken, err := s.repo.EmailTaken(ctx, email, e.ID); err != nil {
			return err
		} else if taken {
			return apperror.Conflict("another employee already uses this email")
		}
	}
	if err := s.checkRefs(ctx, e.ID, in); err != nil {
		return err
	}
	join, err := civil.ParseDate(in.JoinDate)
	if err != nil {
		return apperror.Field("joinDate", "must be a date in YYYY-MM-DD format")
	}
	var birth, term civil.Date
	if in.BirthDate != "" {
		birth, _ = civil.ParseDate(in.BirthDate)
		if !birth.Before(civil.DateOf(now)) {
			return apperror.Field("birthDate", "must be in the past")
		}
	}
	status := in.Status
	if status == "" {
		status = StatusActive
	}
	if in.TerminationDate != "" {
		term, _ = civil.ParseDate(in.TerminationDate)
	}
	if status == StatusTerminated && term.IsZero() {
		term = e.TerminationDate
		if term.IsZero() {
			term = civil.DateOf(now)
		}
	}
	if status != StatusTerminated {
		term = civil.Date{}
	}
	if !term.IsZero() && term.Before(join) {
		return apperror.Field("terminationDate", "must not be before joinDate")
	}

	e.EmployeeNumber, e.FullName, e.Email, e.Phone = number, strings.TrimSpace(in.FullName), email, in.Phone
	e.Gender, e.BirthDate, e.Address = in.Gender, birth, in.Address
	e.EmergencyContactName, e.EmergencyContactPhone, e.EmergencyContactRelation = in.EmergencyContact.Name, in.EmergencyContact.Phone, in.EmergencyContact.Relation
	e.DepartmentID, e.PositionID, e.ManagerID = ptrOf(in.DepartmentID), ptrOf(in.PositionID), ptrOf(in.ManagerID)
	e.JoinDate, e.EmploymentType, e.Status, e.TerminationDate, e.UpdatedAt = join, in.EmploymentType, status, term, now
	return nil
}

func (s *Service) checkRefs(ctx context.Context, selfID string, in CreateEmployeeInput) error {
	if in.DepartmentID != "" {
		if ok, err := s.org.DepartmentExists(ctx, in.DepartmentID); err != nil {
			return err
		} else if !ok {
			return apperror.Field("departmentId", "department not found")
		}
	}
	if in.PositionID != "" {
		if ok, err := s.org.PositionExists(ctx, in.PositionID); err != nil {
			return err
		} else if !ok {
			return apperror.Field("positionId", "position not found")
		}
	}
	if ok, err := s.org.WorkLocationsExist(ctx, in.WorkLocationIDs); err != nil {
		return err
	} else if !ok {
		return apperror.Field("workLocationIds", "one or more work locations not found")
	}
	if in.PrimaryWorkLocationID != "" && !slices.Contains(in.WorkLocationIDs, in.PrimaryWorkLocationID) {
		return apperror.Field("primaryWorkLocationId", "must be one of workLocationIds")
	}
	if in.ManagerID != "" {
		return s.checkManager(ctx, selfID, in.ManagerID)
	}
	return nil
}

// checkManager rejects unknown managers, self-management and reporting-line cycles.
func (s *Service) checkManager(ctx context.Context, selfID, managerID string) error {
	if managerID == selfID {
		return apperror.Field("managerId", "an employee cannot be their own manager")
	}
	seen := map[string]bool{}
	cur := managerID
	for depth := 0; cur != "" && depth < 100; depth++ {
		if cur == selfID {
			return apperror.Field("managerId", "would create a reporting-line cycle")
		}
		if seen[cur] {
			return nil
		}
		seen[cur] = true
		m, err := s.repo.Get(ctx, cur)
		if errors.Is(err, database.ErrNotFound) {
			if cur == managerID {
				return apperror.Field("managerId", "manager not found")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if cur == managerID && m.Status == StatusTerminated {
			return apperror.Field("managerId", "manager is terminated")
		}
		cur = strOf(m.ManagerID)
	}
	return nil
}

func (s *Service) setLinks(ctx context.Context, employeeID string, in CreateEmployeeInput, now time.Time) ([]WorkLocationLink, error) {
	if err := s.repo.SetLinks(ctx, employeeID, in.WorkLocationIDs, in.PrimaryWorkLocationID, now); err != nil {
		return nil, err
	}
	links, err := s.repo.Links(ctx, []string{employeeID})
	if err != nil {
		return nil, err
	}
	return links[employeeID], nil
}

// Delete soft-deletes an employee record and revokes their access. Prefer terminating employees:
// a deleted record disappears from history views.
func (s *Service) Delete(ctx context.Context, id string) error {
	return s.tx.InTx(ctx, func(ctx context.Context) error {
		e, err := s.repo.Get(ctx, id)
		if errors.Is(err, database.ErrNotFound) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if err := s.accounts.DisableForEmployee(ctx, id); err != nil {
			return err
		}
		if err := s.repo.SoftDelete(ctx, e.ID, s.now().UTC()); err != nil {
			return err
		}
		_ = s.audit.Record(ctx, tableEmployee, id, "delete", nil)
		return nil
	})
}

// Invite creates or re-sends the account invite of an employee (FR-2.6). Granting tenant_admin or
// hr is reserved to tenant admins.
func (s *Service) Invite(ctx context.Context, id string, in InviteEmployeeInput) (auth.InviteOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return auth.InviteOutput{}, err
	}
	role := tenancy.Role(in.Role)
	if role == "" {
		role = tenancy.RoleEmployee
	}
	if (role == tenancy.RoleTenantAdmin || role == tenancy.RoleHR) && p.Role != tenancy.RoleTenantAdmin {
		return auth.InviteOutput{}, apperror.Forbidden("only a tenant admin can grant the " + string(role) + " role")
	}
	e, err := s.repo.Get(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return auth.InviteOutput{}, errNotFound
	}
	if err != nil {
		return auth.InviteOutput{}, err
	}
	if e.Status == StatusTerminated {
		return auth.InviteOutput{}, apperror.Conflict("terminated employees cannot be invited")
	}
	return s.accounts.InviteForEmployee(ctx, e.ID, e.Email, e.FullName, role)
}

// Deactivate revokes an employee's access, optionally terminating the employee.
func (s *Service) Deactivate(ctx context.Context, id string, in DeactivateEmployeeInput) (EmployeeOutput, error) {
	var out EmployeeOutput
	err := s.tx.InTx(ctx, func(ctx context.Context) error {
		e, err := s.repo.Get(ctx, id)
		if errors.Is(err, database.ErrNotFound) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if err := s.accounts.DisableForEmployee(ctx, id); err != nil {
			return err
		}
		if in.Terminate && e.Status != StatusTerminated {
			before := e.profile()
			term := civil.DateOf(s.now().UTC())
			if in.TerminationDate != "" {
				term, _ = civil.ParseDate(in.TerminationDate)
			}
			e.Status, e.TerminationDate, e.UpdatedAt = StatusTerminated, term, s.now().UTC()
			if err := s.repo.Update(ctx, e); err != nil {
				return err
			}
			_ = s.audit.Record(ctx, tableEmployee, e.ID, "update", audit.Diff(before, e.profile()))
		}
		_ = s.audit.Record(ctx, tableEmployee, e.ID, "deactivate", map[string]any{"terminate": in.Terminate})
		links, err := s.repo.Links(ctx, []string{id})
		if err != nil {
			return err
		}
		out = toEmployeeOutput(e, links[id])
		return nil
	})
	return out, err
}

// ---- Self-service ----

func (s *Service) myEmployee(ctx context.Context) (Employee, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return Employee{}, err
	}
	if p.EmployeeID == "" {
		return Employee{}, apperror.NotFound("your account is not linked to an employee record")
	}
	e, err := s.repo.Get(ctx, p.EmployeeID)
	if errors.Is(err, database.ErrNotFound) {
		return Employee{}, apperror.NotFound("your account is not linked to an employee record")
	}
	return e, err
}

// GetMyProfile returns the caller's own employee record with related names.
func (s *Service) GetMyProfile(ctx context.Context) (MyProfileOutput, error) {
	e, err := s.myEmployee(ctx)
	if err != nil {
		return MyProfileOutput{}, err
	}
	items, err := s.outputs(ctx, []Employee{e}, true)
	if err != nil {
		return MyProfileOutput{}, err
	}
	d, _ := items[0].(EmployeeDetailOutput)
	return d, nil
}

// UpdateMyProfile edits the self-service fields (phone, address) of the caller.
func (s *Service) UpdateMyProfile(ctx context.Context, in UpdateMyProfileInput) (MyProfileOutput, error) {
	e, err := s.myEmployee(ctx)
	if err != nil {
		return MyProfileOutput{}, err
	}
	before := e.profile()
	if in.Phone != nil {
		e.Phone = strings.TrimSpace(*in.Phone)
	}
	if in.Address != nil {
		e.Address = strings.TrimSpace(*in.Address)
	}
	e.UpdatedAt = s.now().UTC()
	if err := s.repo.Update(ctx, e); err != nil {
		return MyProfileOutput{}, err
	}
	if diff := audit.Diff(before, e.profile()); len(diff) > 0 {
		_ = s.audit.Record(ctx, tableEmployee, e.ID, "self_update", diff)
	}
	return s.GetMyProfile(ctx)
}

// ---- Photo and documents ----

var photoTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png"}

var documentTypes = map[string]string{"application/pdf": ".pdf", "image/jpeg": ".jpg", "image/png": ".png"}

// Upload is a file received from the client.
type Upload struct {
	FileName    string
	ContentType string
	Size        int64
	Body        io.Reader
}

// SetMyPhoto replaces the caller's profile photo.
func (s *Service) SetMyPhoto(ctx context.Context, f Upload) (MyProfileOutput, error) {
	e, err := s.myEmployee(ctx)
	if err != nil {
		return MyProfileOutput{}, err
	}
	if err := s.storePhoto(ctx, &e, f, "self_update"); err != nil {
		return MyProfileOutput{}, err
	}
	return s.GetMyProfile(ctx)
}

// SetPhoto replaces an employee's profile photo (HR).
func (s *Service) SetPhoto(ctx context.Context, id string, f Upload) (EmployeeOutput, error) {
	e, err := s.repo.Get(ctx, id)
	if errors.Is(err, database.ErrNotFound) {
		return EmployeeOutput{}, errNotFound
	}
	if err != nil {
		return EmployeeOutput{}, err
	}
	if err := s.storePhoto(ctx, &e, f, "update"); err != nil {
		return EmployeeOutput{}, err
	}
	links, err := s.repo.Links(ctx, []string{id})
	if err != nil {
		return EmployeeOutput{}, err
	}
	return toEmployeeOutput(e, links[id]), nil
}

func (s *Service) storePhoto(ctx context.Context, e *Employee, f Upload, action string) error {
	ext, ok := photoTypes[f.ContentType]
	if !ok {
		return apperror.Field("file", "photo must be a JPEG or PNG image")
	}
	if f.Size > s.maxUpload {
		return apperror.Field("file", fmt.Sprintf("file is larger than %d bytes", s.maxUpload))
	}
	key := path.Join("tenants", e.TenantID, "employees", e.ID, "photo", uuid.NewString()+ext)
	if err := s.files.Put(ctx, key, io.LimitReader(f.Body, s.maxUpload), f.ContentType); err != nil {
		return err
	}
	e.PhotoKey, e.UpdatedAt = key, s.now().UTC()
	if err := s.repo.Update(ctx, *e); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, tableEmployee, e.ID, action, map[string]any{"photo": audit.Change{Old: nil, New: "uploaded"}})
	return nil
}

// Photo streams an employee's photo if the caller may see the employee.
func (s *Service) Photo(ctx context.Context, id string) (io.ReadCloser, string, error) {
	e, err := s.visible(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if e.PhotoKey == "" {
		return nil, "", apperror.NotFound("employee has no photo")
	}
	rc, err := s.files.Open(ctx, e.PhotoKey)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, "", apperror.NotFound("employee has no photo")
	}
	ct := "image/jpeg"
	if strings.HasSuffix(e.PhotoKey, ".png") {
		ct = "image/png"
	}
	return rc, ct, err
}

// UploadDocument stores an employee document (FR-2.7).
func (s *Service) UploadDocument(ctx context.Context, employeeID string, in UploadDocumentInput, f Upload) (DocumentOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return DocumentOutput{}, err
	}
	e, err := s.repo.Get(ctx, employeeID)
	if errors.Is(err, database.ErrNotFound) {
		return DocumentOutput{}, errNotFound
	}
	if err != nil {
		return DocumentOutput{}, err
	}
	ext, ok := documentTypes[f.ContentType]
	if !ok {
		return DocumentOutput{}, apperror.Field("file", "document must be a PDF, JPEG or PNG")
	}
	if f.Size > s.maxUpload {
		return DocumentOutput{}, apperror.Field("file", fmt.Sprintf("file is larger than %d bytes", s.maxUpload))
	}
	now := s.now().UTC()
	d := Document{ID: uuid.NewString(), EmployeeID: e.ID, DocumentType: in.DocumentType, FileName: path.Base(f.FileName),
		ContentType: f.ContentType, SizeBytes: f.Size, UploadedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
	d.StorageKey = path.Join("tenants", e.TenantID, "employees", e.ID, "documents", d.ID+ext)
	if err := s.files.Put(ctx, d.StorageKey, io.LimitReader(f.Body, s.maxUpload), f.ContentType); err != nil {
		return DocumentOutput{}, err
	}
	if err := s.repo.CreateDocument(ctx, d); err != nil {
		return DocumentOutput{}, err
	}
	_ = s.audit.Record(ctx, tableDocument, d.ID, "create", map[string]any{"employeeId": e.ID, "documentType": d.DocumentType, "fileName": d.FileName})
	return toDocumentOutput(d), nil
}

// ListDocuments returns an employee's documents.
func (s *Service) ListDocuments(ctx context.Context, employeeID string) ([]DocumentOutput, error) {
	if _, err := s.repo.Get(ctx, employeeID); err != nil {
		if errors.Is(err, database.ErrNotFound) {
			return nil, errNotFound
		}
		return nil, err
	}
	rows, err := s.repo.ListDocuments(ctx, employeeID)
	if err != nil {
		return nil, err
	}
	out := make([]DocumentOutput, 0, len(rows))
	for _, d := range rows {
		out = append(out, toDocumentOutput(d))
	}
	return out, nil
}

// OpenDocument streams a document.
func (s *Service) OpenDocument(ctx context.Context, employeeID, id string) (DocumentOutput, io.ReadCloser, error) {
	d, err := s.repo.GetDocument(ctx, employeeID, id)
	if errors.Is(err, database.ErrNotFound) {
		return DocumentOutput{}, nil, apperror.NotFound("document not found")
	}
	if err != nil {
		return DocumentOutput{}, nil, err
	}
	rc, err := s.files.Open(ctx, d.StorageKey)
	if errors.Is(err, storage.ErrNotFound) {
		return DocumentOutput{}, nil, apperror.NotFound("document file not found")
	}
	if err != nil {
		return DocumentOutput{}, nil, err
	}
	_ = s.audit.Record(ctx, tableDocument, d.ID, "download", nil)
	return toDocumentOutput(d), rc, nil
}

// DeleteDocument soft-deletes a document's metadata (the stored file is retained).
func (s *Service) DeleteDocument(ctx context.Context, employeeID, id string) error {
	if _, err := s.repo.GetDocument(ctx, employeeID, id); err != nil {
		if errors.Is(err, database.ErrNotFound) {
			return apperror.NotFound("document not found")
		}
		return err
	}
	if err := s.repo.DeleteDocument(ctx, id, s.now().UTC()); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, tableDocument, id, "delete", nil)
	return nil
}

// ---- Directory for other modules ----

// Brief returns the summary of one employee of the caller's tenant.
func (s *Service) Brief(ctx context.Context, id string) (Brief, error) {
	rows, err := s.Briefs(ctx, []string{id}, "", "")
	if err != nil {
		return Brief{}, err
	}
	if len(rows) == 0 {
		return Brief{}, database.ErrNotFound
	}
	return rows[0], nil
}

// Briefs returns non-terminated employees filtered by ids (nil = all), department and manager.
func (s *Service) Briefs(ctx context.Context, ids []string, departmentID, managerID string) ([]Brief, error) {
	rows, _, err := s.repo.List(ctx, ListParams{IDs: ids, DepartmentID: departmentID, ManagerID: managerID, NotTerminated: true})
	if err != nil {
		return nil, err
	}
	eids := make([]string, len(rows))
	for i, e := range rows {
		eids[i] = e.ID
	}
	links, err := s.repo.Links(ctx, eids)
	if err != nil {
		return nil, err
	}
	out := make([]Brief, 0, len(rows))
	for _, e := range rows {
		b := Brief{ID: e.ID, EmployeeNumber: e.EmployeeNumber, FullName: e.FullName, Status: e.Status,
			ManagerID: strOf(e.ManagerID), DepartmentID: strOf(e.DepartmentID), WorkLocationIDs: []string{}, JoinDate: e.JoinDate}
		for _, l := range links[e.ID] {
			b.WorkLocationIDs = append(b.WorkLocationIDs, l.WorkLocationID)
		}
		out = append(out, b)
	}
	return out, nil
}
