-- statutory_setting: Statutory deduction (BPJS + PPh 21) switches and tenant-level parameters of one company. One live row per tenant, created with defaults on first read. Changes are audited. All defaults come from third-party summaries and stay needs_verification until a tenant admin confirms them.
--   tenant_id: tenant.id
--   statutory_enabled: false by default; when false payroll runs add no statutory lines
--   jkk_rate_percent: BPJS JKK employer rate in percent (risk class 0.24 / 0.54 / 0.89 / 1.27 / 1.74)
--   include_employer_bpjs_taxable: employer-paid JKK, JKM and Kesehatan premium count as taxable income for PPh 21
--   non_npwp_surcharge_enabled: apply the non-NPWP surcharge in the annual PPh 21 calculation
--   non_npwp_surcharge_percent: surcharge in percent (20 = tax x 120%)
--   biaya_jabatan_percent: occupational cost deduction in percent of gross
--   biaya_jabatan_monthly_cap: maximum occupational cost deduction per month worked, whole rupiah
--   umk_floor: optional regional minimum wage; BPJS Kesehatan wage base is never below it; NULL or 0 = none
--   needs_verification: true until a tenant admin confirmed the values
--   confirmed_by: tenant_user.id that confirmed
--   confirmed_at: instant of confirmation
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS statutory_setting (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    statutory_enabled BOOLEAN,
    jkk_rate_percent NUMERIC(7,4),
    include_employer_bpjs_taxable BOOLEAN,
    non_npwp_surcharge_enabled BOOLEAN,
    non_npwp_surcharge_percent NUMERIC(7,4),
    biaya_jabatan_percent NUMERIC(7,4),
    biaya_jabatan_monthly_cap BIGINT,
    umk_floor BIGINT,
    needs_verification BOOLEAN,
    confirmed_by VARCHAR(36),
    confirmed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);
