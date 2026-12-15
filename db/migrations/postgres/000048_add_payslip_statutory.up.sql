-- payslip: statutory (BPJS + PPh 21) snapshot columns.
--   employer_cost_total: employer BPJS cost of the payslip (not part of net), whole rupiah
--   taxable_income: income PPh 21 was based on this month (taxable gross plus employer BPJS benefit when enabled)
--   pension_contribution: employee JHT + JP contribution of this month (deducted in the annual PPh 21 calculation)
--   pph21: PPh 21 withheld this month
--   statutory_snapshot: JSON of the rule versions and parameters used (empty when statutory calculation was off)
ALTER TABLE payslip ADD COLUMN IF NOT EXISTS employer_cost_total BIGINT;
ALTER TABLE payslip ADD COLUMN IF NOT EXISTS taxable_income BIGINT;
ALTER TABLE payslip ADD COLUMN IF NOT EXISTS pension_contribution BIGINT;
ALTER TABLE payslip ADD COLUMN IF NOT EXISTS pph21 BIGINT;
ALTER TABLE payslip ADD COLUMN IF NOT EXISTS statutory_snapshot TEXT;
