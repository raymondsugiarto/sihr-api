-- plan: self-serve catalog attributes (pricing 2026-12).
--   kind: free | self_serve | enterprise | custom (NULL = custom: assigned by an admin only, never sold in the portal)
--   sort_order: catalog order, ascending (also the upgrade path: the next plan up is the next sort_order)
--   selfie_retention_days: how long attendance selfies are kept for tenants on this plan
ALTER TABLE plan ADD COLUMN IF NOT EXISTS kind VARCHAR(20);
ALTER TABLE plan ADD COLUMN IF NOT EXISTS sort_order INTEGER;
ALTER TABLE plan ADD COLUMN IF NOT EXISTS selfie_retention_days INTEGER;
