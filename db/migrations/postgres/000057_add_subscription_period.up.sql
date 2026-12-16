-- tenant_subscription: paid period, enterprise contract and overage bookkeeping.
--   status now also takes: free (Gratis after a trial or a lapsed plan) | enterprise (contract billing)
--   period_start / period_end: the period already paid for (self-serve) or the contract period (enterprise)
--   overage_billed_through: last day whose overage has been invoiced (overage is billed monthly in arrears)
--   contract_number / contract_start / contract_end / contract_terms: enterprise contract, entered by a SaaS admin
--   contract_max_employees: employee cap agreed in the enterprise contract
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS period_start DATE;
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS period_end DATE;
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS overage_billed_through DATE;
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS contract_number VARCHAR(50);
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS contract_start DATE;
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS contract_end DATE;
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS contract_terms TEXT;
ALTER TABLE tenant_subscription ADD COLUMN IF NOT EXISTS contract_max_employees INTEGER;
