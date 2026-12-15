-- employee_tax_profile: PPh 21 and BPJS enrolment data of one employee. One live row per employee, updated in place (every change is audited). The tax number is sensitive: masked in logs and audit.
--   tenant_id: tenant.id
--   employee_id: employee.id
--   ptkp_status: TK/0 TK/1 TK/2 TK/3 K/0 K/1 K/2 K/3
--   tax_number: NPWP or NIK, digits only; empty = none (non-NPWP surcharge applies in the annual calculation)
--   tax_enabled: false = no PPh 21 is withheld
--   bpjs_kesehatan: enrolled in BPJS Kesehatan
--   bpjs_jht: enrolled in BPJS Ketenagakerjaan JHT
--   bpjs_jp: enrolled in BPJS Ketenagakerjaan JP
--   updated_by: tenant_user.id that last changed the profile
--   created_at: set by the app on insert
--   updated_at: set by the app on every update
--   deleted_at: soft delete; NULL = live row
CREATE TABLE IF NOT EXISTS employee_tax_profile (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id VARCHAR(36),
    employee_id VARCHAR(36),
    ptkp_status VARCHAR(10),
    tax_number VARCHAR(30),
    tax_enabled BOOLEAN,
    bpjs_kesehatan BOOLEAN,
    bpjs_jht BOOLEAN,
    bpjs_jp BOOLEAN,
    updated_by VARCHAR(36),
    created_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ
);
