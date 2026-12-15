package payroll

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// StatutoryRepository stores the stage 4 rule tables, tax profiles and the year-to-date figures of
// the caller's tenant. It never returns apperror values; rule rows are versioned and "replace"
// operations retire (soft delete) the old rows of the version before inserting the new ones.
type StatutoryRepository interface {
	// GetStatSetting returns database.ErrNotFound until the tenant's defaults were seeded.
	GetStatSetting(ctx context.Context) (StatutorySetting, error)
	CreateStatSetting(ctx context.Context, s StatutorySetting) error
	UpdateStatSetting(ctx context.Context, s StatutorySetting) error

	ListRates(ctx context.Context) ([]StatutoryRate, error)
	CreateRate(ctx context.Context, r StatutoryRate) error
	UpdateRate(ctx context.Context, r StatutoryRate) error

	ListBrackets(ctx context.Context) ([]StatutoryBracket, error)
	// ReplaceBrackets retires the rows of the version (same effective_from) and inserts rows.
	ReplaceBrackets(ctx context.Context, from civil.Date, rows []StatutoryBracket, now time.Time) error
	ListPTKP(ctx context.Context) ([]StatutoryPTKP, error)
	ReplacePTKP(ctx context.Context, from civil.Date, rows []StatutoryPTKP, now time.Time) error
	ListTER(ctx context.Context) ([]StatutoryTERRate, error)
	// ReplaceTER retires the rows of the category and version and inserts rows.
	ReplaceTER(ctx context.Context, category string, from civil.Date, rows []StatutoryTERRate, now time.Time) error

	// ConfirmRules marks every live rule row that still needs verification as confirmed.
	ConfirmRules(ctx context.Context, by string, at time.Time) error
	CreateConfirmation(ctx context.Context, c StatutoryConfirmation) error

	GetTaxProfile(ctx context.Context, employeeID string) (EmployeeTaxProfile, error)
	TaxProfiles(ctx context.Context) (map[string]EmployeeTaxProfile, error)
	CreateTaxProfile(ctx context.Context, p EmployeeTaxProfile) error
	UpdateTaxProfile(ctx context.Context, p EmployeeTaxProfile) error

	// YearToDate sums the payslips of approved and locked runs of the tax year (yyyy) whose period
	// is before beforePeriod (yyyy-MM), per employee.
	YearToDate(ctx context.Context, year, beforePeriod string) (map[string]YearToDate, error)
}

// GormStatutoryRepository is the PostgreSQL StatutoryRepository.
type GormStatutoryRepository struct{ db *gorm.DB }

// NewGormStatutoryRepository wraps db.
func NewGormStatutoryRepository(db *gorm.DB) *GormStatutoryRepository {
	return &GormStatutoryRepository{db: db}
}

func (r *GormStatutoryRepository) q(ctx context.Context, table string) (*gorm.DB, error) {
	return database.Tenant(ctx, r.db, table)
}

// GetStatSetting returns the live setting row.
func (r *GormStatutoryRepository) GetStatSetting(ctx context.Context) (StatutorySetting, error) {
	q, err := r.q(ctx, tableStatSetting)
	if err != nil {
		return StatutorySetting{}, err
	}
	var s StatutorySetting
	return s, database.Take(q, &s)
}

// CreateStatSetting inserts s.
func (r *GormStatutoryRepository) CreateStatSetting(ctx context.Context, s StatutorySetting) error {
	return database.InsertTenant(ctx, r.db, tableStatSetting, &s, &s.TenantID)
}

// UpdateStatSetting writes every column of s.
func (r *GormStatutoryRepository) UpdateStatSetting(ctx context.Context, s StatutorySetting) error {
	return database.UpdateTenant(ctx, r.db, tableStatSetting, s.ID, &s)
}

// ListRates returns every live rate row, oldest version first.
func (r *GormStatutoryRepository) ListRates(ctx context.Context) ([]StatutoryRate, error) {
	q, err := r.q(ctx, tableStatRate)
	if err != nil {
		return nil, err
	}
	var rows []StatutoryRate
	if err := q.Order("statutory_rate.program, statutory_rate.effective_from, statutory_rate.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list statutory rates: %w", err)
	}
	return rows, nil
}

// CreateRate inserts rate.
func (r *GormStatutoryRepository) CreateRate(ctx context.Context, rate StatutoryRate) error {
	return database.InsertTenant(ctx, r.db, tableStatRate, &rate, &rate.TenantID)
}

// UpdateRate writes every column of rate.
func (r *GormStatutoryRepository) UpdateRate(ctx context.Context, rate StatutoryRate) error {
	return database.UpdateTenant(ctx, r.db, tableStatRate, rate.ID, &rate)
}

// ListBrackets returns every live bracket row.
func (r *GormStatutoryRepository) ListBrackets(ctx context.Context) ([]StatutoryBracket, error) {
	q, err := r.q(ctx, tableStatBracket)
	if err != nil {
		return nil, err
	}
	var rows []StatutoryBracket
	if err := q.Order("statutory_bracket.effective_from, statutory_bracket.sort_order, statutory_bracket.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list statutory brackets: %w", err)
	}
	return rows, nil
}

// retire soft-deletes the live rows of table matching where.
func (r *GormStatutoryRepository) retire(ctx context.Context, table string, now time.Time, where string, args ...any) error {
	q, err := r.q(ctx, table)
	if err != nil {
		return err
	}
	if err := q.Where(where, args...).Updates(map[string]any{"deleted_at": now, "updated_at": now}).Error; err != nil {
		return fmt.Errorf("retire %s rows: %w", table, err)
	}
	return nil
}

// ReplaceBrackets retires the version and inserts rows.
func (r *GormStatutoryRepository) ReplaceBrackets(ctx context.Context, from civil.Date, rows []StatutoryBracket, now time.Time) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	if err := r.retire(ctx, tableStatBracket, now, tableStatBracket+".effective_from = ?", from); err != nil {
		return err
	}
	for i := range rows {
		rows[i].TenantID = tid
	}
	if len(rows) == 0 {
		return nil
	}
	if err := database.Conn(ctx, r.db).Table(tableStatBracket).CreateInBatches(&rows, 100).Error; err != nil {
		return fmt.Errorf("insert statutory brackets: %w", err)
	}
	return nil
}

// ListPTKP returns every live PTKP row.
func (r *GormStatutoryRepository) ListPTKP(ctx context.Context) ([]StatutoryPTKP, error) {
	q, err := r.q(ctx, tableStatPTKP)
	if err != nil {
		return nil, err
	}
	var rows []StatutoryPTKP
	if err := q.Order("statutory_ptkp.effective_from, statutory_ptkp.status, statutory_ptkp.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list statutory ptkp: %w", err)
	}
	return rows, nil
}

// ReplacePTKP retires the version and inserts rows.
func (r *GormStatutoryRepository) ReplacePTKP(ctx context.Context, from civil.Date, rows []StatutoryPTKP, now time.Time) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	if err := r.retire(ctx, tableStatPTKP, now, tableStatPTKP+".effective_from = ?", from); err != nil {
		return err
	}
	for i := range rows {
		rows[i].TenantID = tid
	}
	if len(rows) == 0 {
		return nil
	}
	if err := database.Conn(ctx, r.db).Table(tableStatPTKP).CreateInBatches(&rows, 100).Error; err != nil {
		return fmt.Errorf("insert statutory ptkp: %w", err)
	}
	return nil
}

// ListTER returns every live TER row.
func (r *GormStatutoryRepository) ListTER(ctx context.Context) ([]StatutoryTERRate, error) {
	q, err := r.q(ctx, tableStatTER)
	if err != nil {
		return nil, err
	}
	var rows []StatutoryTERRate
	if err := q.Order("statutory_ter_rate.category, statutory_ter_rate.effective_from, statutory_ter_rate.sort_order, statutory_ter_rate.id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list statutory ter: %w", err)
	}
	return rows, nil
}

// ReplaceTER retires the category's version and inserts rows.
func (r *GormStatutoryRepository) ReplaceTER(ctx context.Context, category string, from civil.Date, rows []StatutoryTERRate, now time.Time) error {
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return err
	}
	if err := r.retire(ctx, tableStatTER, now, tableStatTER+".category = ? AND "+tableStatTER+".effective_from = ?", category, from); err != nil {
		return err
	}
	for i := range rows {
		rows[i].TenantID = tid
	}
	if len(rows) == 0 {
		return nil
	}
	if err := database.Conn(ctx, r.db).Table(tableStatTER).CreateInBatches(&rows, 200).Error; err != nil {
		return fmt.Errorf("insert statutory ter rows: %w", err)
	}
	return nil
}

// ConfirmRules marks every unconfirmed live rule row of the tenant as confirmed.
func (r *GormStatutoryRepository) ConfirmRules(ctx context.Context, by string, at time.Time) error {
	for _, table := range []string{tableStatSetting, tableStatRate, tableStatBracket, tableStatPTKP, tableStatTER} {
		q, err := r.q(ctx, table)
		if err != nil {
			return err
		}
		if err := q.Where(table+".needs_verification = ?", true).
			Updates(map[string]any{"needs_verification": false, "confirmed_by": by, "confirmed_at": at, "updated_at": at}).Error; err != nil {
			return fmt.Errorf("confirm %s rows: %w", table, err)
		}
	}
	return nil
}

// CreateConfirmation inserts c.
func (r *GormStatutoryRepository) CreateConfirmation(ctx context.Context, c StatutoryConfirmation) error {
	return database.InsertTenant(ctx, r.db, tableStatConfirm, &c, &c.TenantID)
}

// GetTaxProfile returns database.ErrNotFound when the employee has none.
func (r *GormStatutoryRepository) GetTaxProfile(ctx context.Context, employeeID string) (EmployeeTaxProfile, error) {
	q, err := r.q(ctx, tableTaxProfile)
	if err != nil {
		return EmployeeTaxProfile{}, err
	}
	var p EmployeeTaxProfile
	return p, database.Take(q.Where("employee_tax_profile.employee_id = ?", employeeID), &p)
}

// TaxProfiles returns every live profile keyed by employee id.
func (r *GormStatutoryRepository) TaxProfiles(ctx context.Context) (map[string]EmployeeTaxProfile, error) {
	q, err := r.q(ctx, tableTaxProfile)
	if err != nil {
		return nil, err
	}
	var rows []EmployeeTaxProfile
	if err := q.Order("employee_tax_profile.created_at ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list tax profiles: %w", err)
	}
	out := make(map[string]EmployeeTaxProfile, len(rows))
	for _, p := range rows {
		out[p.EmployeeID] = p
	}
	return out, nil
}

// CreateTaxProfile inserts p.
func (r *GormStatutoryRepository) CreateTaxProfile(ctx context.Context, p EmployeeTaxProfile) error {
	return database.InsertTenant(ctx, r.db, tableTaxProfile, &p, &p.TenantID)
}

// UpdateTaxProfile writes every column of p.
func (r *GormStatutoryRepository) UpdateTaxProfile(ctx context.Context, p EmployeeTaxProfile) error {
	return database.UpdateTenant(ctx, r.db, tableTaxProfile, p.ID, &p)
}

// YearToDate sums the earlier payslips of the tax year of approved and locked runs.
func (r *GormStatutoryRepository) YearToDate(ctx context.Context, year, beforePeriod string) (map[string]YearToDate, error) {
	q, err := r.q(ctx, tablePayslip)
	if err != nil {
		return nil, err
	}
	var rows []Payslip
	err = q.Joins("JOIN payroll_run ON payroll_run.id = payslip.run_id AND payroll_run.tenant_id = payslip.tenant_id AND payroll_run.deleted_at IS NULL").
		Where("payroll_run.status IN ?", []string{StatusApproved, StatusLocked}).
		Where("payslip.period LIKE ? AND payslip.period < ?", year+"-%", beforePeriod).
		Select("payslip.employee_id, payslip.period, payslip.taxable_income, payslip.pension_contribution, payslip.pph21, payslip.statutory_snapshot").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("year to date: %w", err)
	}
	out := map[string]YearToDate{}
	for _, p := range rows {
		y := out[p.EmployeeID]
		y.Months++
		if p.StatutorySnapshot != "" {
			y.WithStatutory++
		}
		y.Taxable += p.TaxableIncome
		y.Pension += p.PensionContribution
		y.IncomeTax += p.IncomeTax
		out[p.EmployeeID] = y
	}
	return out, nil
}
