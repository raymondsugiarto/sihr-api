package report

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
)

// Repository runs the read-only aggregate queries of the reports for the tenant bound to ctx.
// Every query starts from database.Tenant (tenant_id and deleted_at on the base table) and carries
// the tenant in the ON clause of every join, so a join can never reach another tenant's rows.
type Repository interface {
	HeadcountBy(ctx context.Context, dim Dimension, f HeadcountFilter) ([]CountRow, error)
	Movements(ctx context.Context, f MovementFilter) ([]MovementRow, int64, error)
	LeaveRequestCounts(ctx context.Context, f LeaveFilter) ([]LeaveCountRow, error)
	LeaveDaysTaken(ctx context.Context, f LeaveFilter) ([]LeaveDaysRow, error)
	LeaveOn(ctx context.Context, date civil.Date, s Scope, limit int) ([]LeaveTodayRow, int64, error)
	OvertimeTotals(ctx context.Context, f OvertimeFilter) (OvertimeTotals, error)
	OvertimeTop(ctx context.Context, f OvertimeFilter, limit int) ([]OvertimeTopRow, error)
}

// GormRepository is the PostgreSQL Repository.
type GormRepository struct {
	db *gorm.DB
}

// NewGormRepository wraps db.
func NewGormRepository(db *gorm.DB) *GormRepository { return &GormRepository{db: db} }

// joinEmployee joins the live employee of the same tenant to base (the table that has employee_id).
func joinEmployee(q *gorm.DB, base string) *gorm.DB {
	return q.Joins(fmt.Sprintf("JOIN employee ON employee.id = %[1]s.employee_id AND employee.tenant_id = %[1]s.tenant_id AND employee.deleted_at IS NULL", base))
}

func joinDepartment(q *gorm.DB, kind string) *gorm.DB {
	return q.Joins(kind + " JOIN department ON department.id = employee.department_id AND department.tenant_id = employee.tenant_id AND department.deleted_at IS NULL")
}

func scoped(q *gorm.DB, s Scope) *gorm.DB {
	if s.ManagerID != "" {
		q = q.Where("employee.manager_id = ?", s.ManagerID)
	}
	return q
}

// dimension describes how one headcount grouping reads its id and label.
type dimension struct {
	joins []string
	id    string
	label string
}

var dimensions = map[Dimension]dimension{
	DimDepartment: {
		joins: []string{"LEFT JOIN department ON department.id = employee.department_id AND department.tenant_id = employee.tenant_id AND department.deleted_at IS NULL"},
		id:    "COALESCE(employee.department_id, '')", label: "COALESCE(department.name, '')",
	},
	DimPosition: {
		joins: []string{"LEFT JOIN job_position ON job_position.id = employee.position_id AND job_position.tenant_id = employee.tenant_id AND job_position.deleted_at IS NULL"},
		id:    "COALESCE(employee.position_id, '')", label: "COALESCE(job_position.name, '')",
	},
	DimWorkLocation: {
		// The primary work location; employees without a link are grouped under the empty id.
		joins: []string{
			"LEFT JOIN employee_work_location ON employee_work_location.employee_id = employee.id AND employee_work_location.tenant_id = employee.tenant_id AND employee_work_location.is_primary = TRUE AND employee_work_location.deleted_at IS NULL",
			"LEFT JOIN work_location ON work_location.id = employee_work_location.work_location_id AND work_location.tenant_id = employee.tenant_id AND work_location.deleted_at IS NULL",
		},
		id: "COALESCE(work_location.id, '')", label: "COALESCE(work_location.name, '')",
	},
	DimEmploymentType: {id: "COALESCE(employee.employment_type, '')", label: "COALESCE(employee.employment_type, '')"},
	DimStatus:         {id: "COALESCE(employee.status, '')", label: "COALESCE(employee.status, '')"},
}

// HeadcountBy counts the employees employed on f.AsOf per dimension, largest group first. One
// GROUP BY over employee (index-free, tenant-bounded): cost is a scan of the tenant's employees.
func (r *GormRepository) HeadcountBy(ctx context.Context, dim Dimension, f HeadcountFilter) ([]CountRow, error) {
	d, ok := dimensions[dim]
	if !ok {
		return nil, fmt.Errorf("unknown headcount dimension %q", dim)
	}
	q, err := database.Tenant(ctx, r.db, "employee")
	if err != nil {
		return nil, err
	}
	for _, j := range d.joins {
		q = q.Joins(j)
	}
	q = scoped(q, f.Scope)
	q = q.Where("(employee.join_date IS NULL OR employee.join_date <= ?)", f.AsOf).
		Where("(employee.termination_date IS NULL OR employee.termination_date > ?)", f.AsOf)
	var rows []CountRow
	err = q.Select(fmt.Sprintf("%s AS item_id, %s AS item_label, COUNT(DISTINCT employee.id) AS item_count", d.id, d.label)).
		Group(d.id + ", " + d.label).
		Order("item_count DESC, item_label, item_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("headcount by %s: %w", dim, err)
	}
	return rows, nil
}

// Movements lists the employees who joined or left in (From, To], newest first, and their total.
func (r *GormRepository) Movements(ctx context.Context, f MovementFilter) ([]MovementRow, int64, error) {
	col := "employee.join_date"
	if f.Kind == Leavers {
		col = "employee.termination_date"
	}
	build := func() (*gorm.DB, error) {
		q, err := database.Tenant(ctx, r.db, "employee")
		if err != nil {
			return nil, err
		}
		q = joinDepartment(q, "LEFT")
		q = scoped(q, f.Scope)
		return q.Where(col+" > ? AND "+col+" <= ?", f.From, f.To), nil
	}
	q, err := build()
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count %s: %w", f.Kind, err)
	}
	q, err = build()
	if err != nil {
		return nil, 0, err
	}
	var rows []MovementRow
	err = q.Select("employee.id AS employee_id, employee.employee_number AS employee_number, employee.full_name AS employee_name, " +
		"COALESCE(department.name, '') AS department_name, " + col + " AS event_date").
		Order(col + " DESC, employee.full_name, employee.id").Limit(f.Limit).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("list %s: %w", f.Kind, err)
	}
	return rows, total, nil
}

func leaveFilters(q *gorm.DB, base string, f LeaveFilter) *gorm.DB {
	q = scoped(q, f.Scope)
	if f.LeaveTypeID != "" {
		q = q.Where(base+".leave_type_id = ?", f.LeaveTypeID)
	}
	if f.DepartmentID != "" {
		q = q.Where("employee.department_id = ?", f.DepartmentID)
	}
	if f.EmployeeID != "" {
		q = q.Where(base+".employee_id = ?", f.EmployeeID)
	}
	return q
}

// LeaveRequestCounts counts the requests overlapping [From, To] per employee and leave type, split
// by status, in one GROUP BY with conditional aggregation.
func (r *GormRepository) LeaveRequestCounts(ctx context.Context, f LeaveFilter) ([]LeaveCountRow, error) {
	q, err := database.Tenant(ctx, r.db, "leave_request")
	if err != nil {
		return nil, err
	}
	q = joinEmployee(q, "leave_request")
	q = joinDepartment(q, "LEFT")
	q = q.Joins("JOIN leave_type ON leave_type.id = leave_request.leave_type_id AND leave_type.tenant_id = leave_request.tenant_id").
		Where("leave_request.start_date <= ? AND leave_request.end_date >= ?", f.To, f.From)
	q = leaveFilters(q, "leave_request", f)
	var rows []LeaveCountRow
	err = q.Select(`leave_request.employee_id AS employee_id, employee.employee_number AS employee_number, employee.full_name AS employee_name,
		COALESCE(employee.department_id, '') AS department_id, COALESCE(department.name, '') AS department_name,
		leave_request.leave_type_id AS leave_type_id, leave_type.code AS leave_type_code, leave_type.name AS leave_type_name,
		COUNT(*) FILTER (WHERE leave_request.status = 'pending') AS pending_requests,
		COUNT(*) FILTER (WHERE leave_request.status = 'approved') AS approved_requests,
		COUNT(*) FILTER (WHERE leave_request.status = 'rejected') AS rejected_requests,
		COUNT(*) FILTER (WHERE leave_request.status = 'cancelled') AS cancelled_requests`).
		Group(`leave_request.employee_id, employee.employee_number, employee.full_name, employee.department_id, department.name,
		leave_request.leave_type_id, leave_type.code, leave_type.name`).
		Order("employee.employee_number, employee.full_name, leave_type.code, leave_request.employee_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("leave request counts: %w", err)
	}
	return rows, nil
}

// LeaveDaysTaken sums the approved leave units whose date falls in [From, To], per employee and type.
func (r *GormRepository) LeaveDaysTaken(ctx context.Context, f LeaveFilter) ([]LeaveDaysRow, error) {
	q, err := database.Tenant(ctx, r.db, "leave_request_day")
	if err != nil {
		return nil, err
	}
	q = joinEmployee(q, "leave_request_day")
	q = q.Joins("JOIN leave_request ON leave_request.id = leave_request_day.leave_request_id AND leave_request.tenant_id = leave_request_day.tenant_id "+
		"AND leave_request.deleted_at IS NULL AND leave_request.status = 'approved'").
		Where("leave_request_day.leave_date >= ? AND leave_request_day.leave_date <= ?", f.From, f.To)
	q = leaveFilters(q, "leave_request_day", f)
	var rows []LeaveDaysRow
	err = q.Select("leave_request_day.employee_id AS employee_id, leave_request_day.leave_type_id AS leave_type_id, COALESCE(SUM(leave_request_day.units), 0) AS days_taken").
		Group("leave_request_day.employee_id, leave_request_day.leave_type_id").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("leave days taken: %w", err)
	}
	return rows, nil
}

// LeaveOn lists up to limit employees on approved leave on date (one row per employee and type) and
// the number of distinct employees on leave.
func (r *GormRepository) LeaveOn(ctx context.Context, date civil.Date, s Scope, limit int) ([]LeaveTodayRow, int64, error) {
	build := func() (*gorm.DB, error) {
		q, err := database.Tenant(ctx, r.db, "leave_request_day")
		if err != nil {
			return nil, err
		}
		q = joinEmployee(q, "leave_request_day")
		q = q.Joins("JOIN leave_request ON leave_request.id = leave_request_day.leave_request_id AND leave_request.tenant_id = leave_request_day.tenant_id "+
			"AND leave_request.deleted_at IS NULL AND leave_request.status = 'approved'").
			Joins("JOIN leave_type ON leave_type.id = leave_request_day.leave_type_id AND leave_type.tenant_id = leave_request_day.tenant_id").
			Where("leave_request_day.leave_date = ?", date)
		return scoped(q, s), nil
	}
	q, err := build()
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := q.Distinct("leave_request_day.employee_id").Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count employees on leave: %w", err)
	}
	q, err = build()
	if err != nil {
		return nil, 0, err
	}
	var rows []LeaveTodayRow
	err = q.Select(`leave_request_day.employee_id AS employee_id, employee.employee_number AS employee_number, employee.full_name AS employee_name,
		leave_request_day.leave_type_id AS leave_type_id, leave_type.code AS leave_type_code, leave_type.name AS leave_type_name,
		SUM(leave_request_day.units) AS units`).
		Group("leave_request_day.employee_id, employee.employee_number, employee.full_name, leave_request_day.leave_type_id, leave_type.code, leave_type.name").
		Order("employee.full_name, employee.employee_number, leave_request_day.employee_id, leave_type.code").
		Limit(limit).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("list employees on leave: %w", err)
	}
	return rows, total, nil
}

func overtimeBase(ctx context.Context, db *gorm.DB, f OvertimeFilter) (*gorm.DB, error) {
	q, err := database.Tenant(ctx, db, "overtime_request")
	if err != nil {
		return nil, err
	}
	q = joinEmployee(q, "overtime_request")
	q = scoped(q, f.Scope)
	return q.Where("overtime_request.status = 'approved' AND overtime_request.work_date >= ? AND overtime_request.work_date <= ?", f.From, f.To), nil
}

// OvertimeTotals sums the approved overtime of the filter (paid minutes are the payroll input).
func (r *GormRepository) OvertimeTotals(ctx context.Context, f OvertimeFilter) (OvertimeTotals, error) {
	q, err := overtimeBase(ctx, r.db, f)
	if err != nil {
		return OvertimeTotals{}, err
	}
	var out OvertimeTotals
	err = q.Select("COUNT(*) AS requests, COUNT(DISTINCT overtime_request.employee_id) AS employees, " +
		"COALESCE(SUM(overtime_request.minutes), 0) AS minutes, COALESCE(SUM(overtime_request.paid_minutes), 0) AS paid_minutes").Scan(&out).Error
	if err != nil {
		return OvertimeTotals{}, fmt.Errorf("overtime totals: %w", err)
	}
	return out, nil
}

// OvertimeTop returns the employees with the most approved paid overtime, at most limit.
func (r *GormRepository) OvertimeTop(ctx context.Context, f OvertimeFilter, limit int) ([]OvertimeTopRow, error) {
	q, err := overtimeBase(ctx, r.db, f)
	if err != nil {
		return nil, err
	}
	var rows []OvertimeTopRow
	err = q.Select("overtime_request.employee_id AS employee_id, employee.employee_number AS employee_number, employee.full_name AS employee_name, " +
		"COUNT(*) AS requests, COALESCE(SUM(overtime_request.paid_minutes), 0) AS paid_minutes").
		Group("overtime_request.employee_id, employee.employee_number, employee.full_name").
		Order("paid_minutes DESC, employee.employee_number, overtime_request.employee_id").Limit(limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("top overtime: %w", err)
	}
	return rows, nil
}
