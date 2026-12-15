-- payroll_run: statutory (BPJS + PPh 21) totals of the run.
--   employer_cost_total: sum of the payslips' employer BPJS cost (not part of net), whole rupiah
--   statutory_applied: true when the last calculation ran with statutory calculation switched on
ALTER TABLE payroll_run ADD COLUMN IF NOT EXISTS employer_cost_total BIGINT;
ALTER TABLE payroll_run ADD COLUMN IF NOT EXISTS statutory_applied BOOLEAN;
