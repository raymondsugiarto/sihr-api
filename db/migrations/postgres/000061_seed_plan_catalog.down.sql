-- Rollback of 000061_seed_plan_catalog.
-- This migration only inserts rows; it changes no schema. Per the database standard (sections 4.2 and 4.5)
-- AI tools do not write DELETE statements: if the seeded catalog must be removed, the project owner
-- soft-deletes the plan rows 7a110000-...-000000000001..6 and plan_price rows 7a120000-...-000000000001..5.
SELECT 1;
