package payroll

import (
	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/export"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type none struct{}

// RegisterRoutes mounts the module under /api/v1/payroll. It implements app.Module. The whole group
// is for tenant admins and HR of the merchant portal; managers and employees get 403, and the
// service refuses them again. approve and lock additionally need a tenant admin.
//
//	GET    /payroll/settings                                  PUT /payroll/settings
//	GET    /payroll/components  POST /payroll/components      GET|PUT|DELETE /payroll/components/{id}
//	GET    /payroll/employees/{employeeId}/salary             PUT (append / correct a history entry)
//	GET    /payroll/employees/{employeeId}/pay-items          POST
//	PUT|DELETE /payroll/employees/{employeeId}/pay-items/{id}
//	POST   /payroll/runs   GET /payroll/runs   GET /payroll/runs/{id}
//	POST   /payroll/runs/{id}/calculate | approve | lock | void
//	GET    /payroll/runs/{id}/payslips   GET /payroll/runs/{id}/payslips/{payslipId}
//	GET    /payroll/runs/{id}/export     ?format=csv|xlsx
//	GET    /payroll/runs/{id}/payslips/{payslipId}/pdf
//	GET|PUT /payroll/employees/{employeeId}/bank-account
//	GET    /payroll/runs/{id}/bank-file  ?format=csv      (tenant admin only; approved or locked runs)
//	GET    /payroll/runs/{id}/bank-file/summary           (tenant admin only)
//
// Stage 4 (BPJS + PPh 21), rules are per tenant data, read by admin and HR, changed by tenant admins only:
//
//	GET|PUT /payroll/statutory/settings      GET|PUT /payroll/statutory/rates
//	GET|PUT /payroll/statutory/brackets      GET|PUT /payroll/statutory/ptkp
//	GET     /payroll/statutory/ter ?category=A|B|C
//	POST    /payroll/statutory/ter/import ?dryRun=true|false   (multipart file + effectiveFrom, or JSON; admin)
//	POST    /payroll/statutory/confirm                         (admin)
//	GET|PUT /payroll/employees/{employeeId}/tax-profile        (PUT admin)
//	GET     /payroll/runs/{id}/statutory-report                (CSV, admin and HR)
//
// Employee self-service lives outside the /payroll group (any signed-in tenant user linked to an
// employee; the employee always comes from the token, never from the request):
//
//	GET    /me/payslips   ?page&pageSize&year    GET /me/payslips/{id}    GET /me/payslips/{id}/pdf
func (h *Handler) RegisterRoutes(r fiber.Router) {
	r.Get("/me/payslips", h.auth, noStore, call(h, nil, "query", false, func(s *Service, c fiber.Ctx, _ []string, in ListMyPayslipsInput) (any, error) {
		return s.ListMyPayslips(c.Context(), in)
	}))
	r.Get("/me/payslips/:id", h.auth, noStore, call(h, []string{"id"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (MyPayslipOutput, error) {
		return s.GetMyPayslip(c.Context(), p[0])
	}))
	r.Get("/me/payslips/:id/pdf", h.auth, serveFile(h, []string{"id"}, func(s *Service, c fiber.Ctx, p []string, _ none) (export.File, error) {
		return s.GetMyPayslipPDF(c.Context(), p[0])
	}))

	g := r.Group("/payroll", h.auth, authn.RequireRoles(tenancy.RoleTenantAdmin, tenancy.RoleHR))
	admin := authn.RequireRoles(tenancy.RoleTenantAdmin)

	g.Get("/settings", call(h, nil, "", false, func(s *Service, c fiber.Ctx, _ []string, _ none) (SettingsOutput, error) {
		return s.Settings(c.Context())
	}))
	g.Put("/settings", call(h, nil, "body", false, func(s *Service, c fiber.Ctx, _ []string, in UpdateSettingsInput) (SettingsOutput, error) {
		return s.UpdateSettings(c.Context(), in)
	}))

	g.Get("/components", call(h, nil, "query", false, func(s *Service, c fiber.Ctx, _ []string, in ListComponentsInput) (any, error) {
		return s.ListComponents(c.Context(), in)
	}))
	g.Post("/components", call(h, nil, "body", true, func(s *Service, c fiber.Ctx, _ []string, in CreateComponentInput) (ComponentOutput, error) {
		return s.CreateComponent(c.Context(), in)
	}))
	g.Get("/components/:id", call(h, []string{"id"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (ComponentOutput, error) {
		return s.GetComponent(c.Context(), p[0])
	}))
	g.Put("/components/:id", call(h, []string{"id"}, "body", false, func(s *Service, c fiber.Ctx, p []string, in UpdateComponentInput) (ComponentOutput, error) {
		return s.UpdateComponent(c.Context(), p[0], in)
	}))
	g.Delete("/components/:id", remove(h, []string{"id"}, func(s *Service, c fiber.Ctx, p []string) error {
		return s.DeleteComponent(c.Context(), p[0])
	}))

	g.Get("/employees/:employeeId/salary", call(h, []string{"employeeId"}, "query", false, func(s *Service, c fiber.Ctx, p []string, in SalaryQueryInput) (SalaryOutput, error) {
		return s.GetSalary(c.Context(), p[0], in)
	}))
	g.Put("/employees/:employeeId/salary", call(h, []string{"employeeId"}, "body", false, func(s *Service, c fiber.Ctx, p []string, in SetSalaryInput) (SalaryOutput, error) {
		return s.SetSalary(c.Context(), p[0], in)
	}))
	g.Get("/employees/:employeeId/pay-items", call(h, []string{"employeeId"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (PayItemListOutput, error) {
		return s.ListPayItems(c.Context(), p[0])
	}))
	g.Post("/employees/:employeeId/pay-items", call(h, []string{"employeeId"}, "body", true, func(s *Service, c fiber.Ctx, p []string, in CreatePayItemInput) (PayItemOutput, error) {
		return s.CreatePayItem(c.Context(), p[0], in)
	}))
	g.Put("/employees/:employeeId/pay-items/:id", call(h, []string{"employeeId", "id"}, "body", false, func(s *Service, c fiber.Ctx, p []string, in UpdatePayItemInput) (PayItemOutput, error) {
		return s.UpdatePayItem(c.Context(), p[0], p[1], in)
	}))
	g.Delete("/employees/:employeeId/pay-items/:id", remove(h, []string{"employeeId", "id"}, func(s *Service, c fiber.Ctx, p []string) error {
		return s.DeletePayItem(c.Context(), p[0], p[1])
	}))

	g.Post("/runs", call(h, nil, "body", true, func(s *Service, c fiber.Ctx, _ []string, in CreateRunInput) (RunOutput, error) {
		return s.CreateRun(c.Context(), in)
	}))
	g.Get("/runs", call(h, nil, "query", false, func(s *Service, c fiber.Ctx, _ []string, in ListRunsInput) (any, error) {
		return s.ListRuns(c.Context(), in)
	}))
	g.Get("/runs/:id", call(h, []string{"id"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (RunOutput, error) {
		return s.GetRun(c.Context(), p[0])
	}))
	g.Post("/runs/:id/calculate", call(h, []string{"id"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (RunOutput, error) {
		return s.Calculate(c.Context(), p[0])
	}))
	g.Post("/runs/:id/approve", admin, call(h, []string{"id"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (RunOutput, error) {
		return s.Approve(c.Context(), p[0])
	}))
	g.Post("/runs/:id/lock", admin, call(h, []string{"id"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (RunOutput, error) {
		return s.Lock(c.Context(), p[0])
	}))
	g.Post("/runs/:id/void", call(h, []string{"id"}, "body", false, func(s *Service, c fiber.Ctx, p []string, in VoidRunInput) (RunOutput, error) {
		return s.Void(c.Context(), p[0], in)
	}))
	g.Get("/runs/:id/payslips", call(h, []string{"id"}, "query", false, func(s *Service, c fiber.Ctx, p []string, in ListPayslipsInput) (any, error) {
		return s.ListPayslips(c.Context(), p[0], in)
	}))
	g.Get("/runs/:id/payslips/:payslipId", call(h, []string{"id", "payslipId"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (PayslipOutput, error) {
		return s.GetPayslip(c.Context(), p[0], p[1])
	}))
	g.Get("/runs/:id/export", download(h))
	g.Get("/runs/:id/payslips/:payslipId/pdf", serveFile(h, []string{"id", "payslipId"}, func(s *Service, c fiber.Ctx, p []string, _ none) (export.File, error) {
		return s.GetPayslipPDF(c.Context(), p[0], p[1])
	}))
	g.Get("/runs/:id/bank-file", admin, serveFile(h, []string{"id"}, func(s *Service, c fiber.Ctx, p []string, in BankFileInput) (export.File, error) {
		return s.BankFile(c.Context(), p[0], in)
	}))
	g.Get("/runs/:id/bank-file/summary", admin, noStore, call(h, []string{"id"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (BankFileSummaryOutput, error) {
		return s.BankFileSummary(c.Context(), p[0])
	}))
	g.Get("/statutory/settings", noStore, call(h, nil, "", false, func(s *Service, c fiber.Ctx, _ []string, _ none) (StatutorySettingsOutput, error) {
		return s.StatutorySettings(c.Context())
	}))
	g.Put("/statutory/settings", admin, call(h, nil, "body", false, func(s *Service, c fiber.Ctx, _ []string, in UpdateStatutorySettingsInput) (StatutorySettingsOutput, error) {
		return s.UpdateStatutorySettings(c.Context(), in)
	}))
	g.Get("/statutory/rates", call(h, nil, "", false, func(s *Service, c fiber.Ctx, _ []string, _ none) (StatutoryRatesOutput, error) {
		return s.StatutoryRates(c.Context())
	}))
	g.Put("/statutory/rates", admin, call(h, nil, "body", false, func(s *Service, c fiber.Ctx, _ []string, in SetStatutoryRateInput) (StatutoryRateOutput, error) {
		return s.SetStatutoryRate(c.Context(), in)
	}))
	g.Get("/statutory/brackets", call(h, nil, "", false, func(s *Service, c fiber.Ctx, _ []string, _ none) (StatutoryBracketsOutput, error) {
		return s.StatutoryBrackets(c.Context())
	}))
	g.Put("/statutory/brackets", admin, call(h, nil, "body", false, func(s *Service, c fiber.Ctx, _ []string, in SetStatutoryBracketsInput) (StatutoryBracketsOutput, error) {
		return s.SetStatutoryBrackets(c.Context(), in)
	}))
	g.Get("/statutory/ptkp", call(h, nil, "", false, func(s *Service, c fiber.Ctx, _ []string, _ none) (StatutoryPTKPOutput, error) {
		return s.StatutoryPTKP(c.Context())
	}))
	g.Put("/statutory/ptkp", admin, call(h, nil, "body", false, func(s *Service, c fiber.Ctx, _ []string, in SetStatutoryPTKPInput) (StatutoryPTKPOutput, error) {
		return s.SetStatutoryPTKP(c.Context(), in)
	}))
	g.Get("/statutory/ter", call(h, nil, "query", false, func(s *Service, c fiber.Ctx, _ []string, in TERQueryInput) (StatutoryTEROutput, error) {
		return s.StatutoryTER(c.Context(), in)
	}))
	g.Post("/statutory/ter/import", admin, h.importTER())
	g.Post("/statutory/confirm", admin, h.confirmStatutory())
	g.Get("/employees/:employeeId/tax-profile", noStore, call(h, []string{"employeeId"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (TaxProfileOutput, error) {
		return s.GetTaxProfile(c.Context(), p[0])
	}))
	g.Put("/employees/:employeeId/tax-profile", admin, noStore, call(h, []string{"employeeId"}, "body", false, func(s *Service, c fiber.Ctx, p []string, in SetTaxProfileInput) (TaxProfileOutput, error) {
		return s.SetTaxProfile(c.Context(), p[0], in)
	}))
	g.Get("/runs/:id/statutory-report", serveFile(h, []string{"id"}, func(s *Service, c fiber.Ctx, p []string, _ none) (export.File, error) {
		return s.StatutoryReport(c.Context(), p[0])
	}))
	g.Get("/employees/:employeeId/bank-account", noStore, call(h, []string{"employeeId"}, "", false, func(s *Service, c fiber.Ctx, p []string, _ none) (BankAccountOutput, error) {
		return s.GetBankAccount(c.Context(), p[0])
	}))
	g.Put("/employees/:employeeId/bank-account", noStore, call(h, []string{"employeeId"}, "body", false, func(s *Service, c fiber.Ctx, p []string, in SetBankAccountInput) (BankAccountOutput, error) {
		return s.SetBankAccount(c.Context(), p[0], in)
	}))
}
