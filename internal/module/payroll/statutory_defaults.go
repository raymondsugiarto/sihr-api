package payroll

import "github.com/yourorg/hr-api/internal/civil"

// Defaults seeded into a tenant on first use. They come from third-party summaries of the
// regulations and have NOT been checked against the official sources: every seeded row starts with
// needs_verification = true and a run cannot be approved until a tenant admin confirms them. They
// are data (copied into the tenant's tables), never read by the calculation directly.

const defaultSource = "third-party summary; verify against the BPJS letter / regulation"

// defaultStatutorySetting is the setting row of a new tenant: statutory calculation is OFF.
func defaultStatutorySetting() StatutorySetting {
	return StatutorySetting{StatutoryEnabled: false, JkkRatePercent: 0.24, IncludeEmployerBpjsTaxable: true,
		NonNpwpSurchargeEnabled: true, NonNpwpSurchargePercent: 20, BiayaJabatanPercent: 5, BiayaJabatanMonthlyCap: 500_000,
		UmkFloor: 0, NeedsVerification: true}
}

// defaultRates are the BPJS rates seeded for a new tenant.
func defaultRates() []StatutoryRate {
	from := civil.MustDate("2026-01-01")
	return []StatutoryRate{
		{Program: ProgramKes, EffectiveFrom: from, EmployeePercent: 1, EmployerPercent: 4, WageCap: 12_000_000, SourceNote: defaultSource},
		{Program: ProgramJHT, EffectiveFrom: from, EmployeePercent: 2, EmployerPercent: 3.7, WageCap: 0, SourceNote: defaultSource},
		{Program: ProgramJP, EffectiveFrom: from, EmployeePercent: 1, EmployerPercent: 2, WageCap: 10_547_400,
			SourceNote: "cap before March 2026 (third-party summary); the cap is adjusted every March"},
		{Program: ProgramJP, EffectiveFrom: civil.MustDate("2026-03-01"), EmployeePercent: 1, EmployerPercent: 2, WageCap: 11_086_300,
			SourceNote: "cap from March 2026 (third-party summary); the cap is adjusted every March"},
		{Program: ProgramJKM, EffectiveFrom: from, EmployeePercent: 0, EmployerPercent: 0.3, WageCap: 0, SourceNote: defaultSource},
	}
}

// defaultBrackets are the UU HPP Art. 17 progressive brackets (annual taxable income, marginal).
func defaultBrackets() []Bracket {
	return []Bracket{
		{Lower: 0, Upper: 60_000_000, RatePercent: 5},
		{Lower: 60_000_000, Upper: 250_000_000, RatePercent: 15},
		{Lower: 250_000_000, Upper: 500_000_000, RatePercent: 25},
		{Lower: 500_000_000, Upper: 5_000_000_000, RatePercent: 30},
		{Lower: 5_000_000_000, Upper: 0, RatePercent: 35},
	}
}

// defaultPTKP is the annual PTKP per status.
func defaultPTKP() map[string]int64 {
	return map[string]int64{
		"TK/0": 54_000_000, "TK/1": 58_500_000, "TK/2": 63_000_000, "TK/3": 67_500_000,
		"K/0": 58_500_000, "K/1": 63_000_000, "K/2": 67_500_000, "K/3": 72_000_000,
	}
}

// defaultRuleStart is the effective date of the seeded brackets and PTKP.
func defaultRuleStart() civil.Date { return civil.MustDate("2024-01-01") }
