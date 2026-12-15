-- =====================================================================================
-- DEV-ONLY demo data for the HR SaaS API. Never run against staging/production.
-- Run once on a freshly migrated, empty database (all 55 migrations applied):
--   psql -U postgres -d hr -f db/seed/seed_dev.sql
--
-- Demo logins (passwords are bcrypt-hashed below):
--   SaaS Admin Portal (http://localhost:3001)
--     superadmin@hr.local   / SuperAdmin123   (super_admin)
--     finance@hr.local      / SuperAdmin123   (finance)
--   Merchant Portal (http://localhost:3000), company code ACME, password Password123
--     admin@acme.test    tenant_admin
--     hr@acme.test       hr
--     manager@acme.test  manager       (direct manager of EMP-0003..0008)
--     citra@acme.test    employee      (mobile)
--     fajar@acme.test    employee      (mobile)
--   Second tenant GLOBEX (trial): owner@globex.test / Password123
--
-- Dates are relative to the "seed week": Monday 2026-11-30, tenant timezone Asia/Jakarta (UTC+7).
-- Roster covers 2026-11-23 .. 2026-12-13; the first two weeks are published, the last is a draft.
-- =====================================================================================
BEGIN;

-- ---------- Platform (SaaS Admin Portal) ----------
INSERT INTO platform_user (id, email, password_hash, full_name, role, status, created_at, updated_at) VALUES
('00000000-0000-4000-8000-000000000001', 'superadmin@hr.local', '$2a$10$NhgJEjBFYx.swpETNKHCYe3qWRULbMEkl8naNOtVbtawsvgNR7jhC', 'Platform Super Admin', 'super_admin', 'active', now(), now()),
('00000000-0000-4000-8000-000000000002', 'finance@hr.local',    '$2a$10$NhgJEjBFYx.swpETNKHCYe3qWRULbMEkl8naNOtVbtawsvgNR7jhC', 'Fina Finance',         'finance',     'active', now(), now());

INSERT INTO plan (id, code, name, description, max_employees, features, is_active, created_at, updated_at) VALUES
('00000000-0000-4000-8000-000000000101', 'STARTER',  'Starter',  'Small teams',       25,  '["attendance","roster"]',                       true, now(), now()),
('00000000-0000-4000-8000-000000000102', 'BUSINESS', 'Business', 'Growing companies', 200, '["attendance","roster","import","documents"]', true, now(), now());

-- ---------- Tenants ----------
INSERT INTO tenant (id, code, name, legal_name, email, phone, address, industry, status, status_reason, plan_id, max_employees,
                    trial_ends_at, activated_at, created_at, updated_at) VALUES
('10000000-0000-4000-8000-000000000001', 'ACME', 'PT Acme Indonesia', 'PT Acme Indonesia Tbk', 'admin@acme.test', '+62215550100',
 'Jl. Jend. Sudirman Kav. 52, Jakarta Pusat', 'Retail', 'active', 'Seed: paid customer', '00000000-0000-4000-8000-000000000102', 200,
 NULL, now(), now() - interval '60 days', now()),
('10000000-0000-4000-8000-000000000002', 'GLOBEX', 'Globex Coffee', 'Globex Coffee', 'owner@globex.test', '+62215550200',
 'Jl. Braga 12, Bandung', 'Food & Beverage', 'trial', NULL, '00000000-0000-4000-8000-000000000101', 25,
 now() + interval '10 days', NULL, now() - interval '4 days', now());

INSERT INTO tenant_setting (id, tenant_id, timezone, locale, working_days, late_grace_minutes, early_leave_grace_minutes,
                            max_accuracy_meters, low_accuracy_action, mock_location_action, device_binding_enabled, approver_mode,
                            clock_in_window_minutes, max_daily_hours, max_weekly_hours, min_rest_hours, created_at, updated_at) VALUES
('11000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'Asia/Jakarta', 'en', '1,2,3,4,5', 10, 10, 100,
 'pending', 'reject', false, 'manager_or_hr', 240, 12, 48, 8, now(), now()),
('11000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000002', 'Asia/Jakarta', 'id', '1,2,3,4,5,6', 10, 10, 100,
 'pending', 'reject', false, 'manager_or_hr', 240, 12, 48, 8, now(), now());

-- ---------- ACME master data ----------
INSERT INTO department (id, tenant_id, code, name, description, created_at, updated_at) VALUES
('20000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'OPS', 'Operations',      'Store operations', now(), now()),
('20000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'HR',  'Human Resources', 'People team',      now(), now()),
('20000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', 'WH',  'Warehouse',       'Logistics',        now(), now());

INSERT INTO job_position (id, tenant_id, code, name, department_id, description, created_at, updated_at) VALUES
('21000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'OPSMGR', 'Operations Manager', '20000000-0000-4000-8000-000000000001', NULL, now(), now()),
('21000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'STAFF',  'Store Staff',        '20000000-0000-4000-8000-000000000001', NULL, now(), now()),
('21000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', 'HRGEN',  'HR Generalist',      '20000000-0000-4000-8000-000000000002', NULL, now(), now()),
('21000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', 'PICKER', 'Warehouse Picker',   '20000000-0000-4000-8000-000000000003', NULL, now(), now());

INSERT INTO work_location (id, tenant_id, code, name, address, latitude, longitude, radius_meters, is_active, created_at, updated_at) VALUES
('22000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'HQ',    'Jakarta HQ',       'Jl. Jend. Sudirman Kav. 52, Jakarta Pusat', -6.2088, 106.8456, 150, true, now(), now()),
('22000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'WHBKS', 'Bekasi Warehouse', 'Kawasan Industri MM2100, Bekasi',          -6.2383, 106.9756, 250, true, now(), now());

-- ---------- ACME employees ----------
INSERT INTO employee (id, tenant_id, employee_number, full_name, email, phone, gender, birth_date, address,
                      emergency_contact_name, emergency_contact_phone, emergency_contact_relation,
                      department_id, position_id, manager_id, join_date, employment_type, status, created_at, updated_at) VALUES
('30000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'EMP-0001', 'Hana Wijaya',     'hr@acme.test',      '+6281200000001', 'female', '1990-04-12', 'Jakarta Selatan', 'Rudi Wijaya', '+6281100000001', 'spouse',  '20000000-0000-4000-8000-000000000002', '21000000-0000-4000-8000-000000000003', NULL,                                   '2022-01-10', 'permanent', 'active', now(), now()),
('30000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'EMP-0002', 'Budi Santoso',    'manager@acme.test', '+6281200000002', 'male',   '1987-09-03', 'Jakarta Timur',   'Sari Santoso','+6281100000002', 'spouse',  '20000000-0000-4000-8000-000000000001', '21000000-0000-4000-8000-000000000001', NULL,                                   '2021-03-01', 'permanent', 'active', now(), now()),
('30000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', 'EMP-0003', 'Citra Lestari',   'citra@acme.test',   '+6281200000003', 'female', '1996-02-21', 'Jakarta Pusat',   'Ani Lestari', '+6281100000003', 'mother',  '20000000-0000-4000-8000-000000000001', '21000000-0000-4000-8000-000000000002', '30000000-0000-4000-8000-000000000002', '2023-06-15', 'permanent', 'active', now(), now()),
('30000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', 'EMP-0004', 'Dewi Anggraini',  'dewi@acme.test',    '+6281200000004', 'female', '1998-11-30', 'Depok',           'Yoga A.',     '+6281100000004', 'brother', '20000000-0000-4000-8000-000000000001', '21000000-0000-4000-8000-000000000002', '30000000-0000-4000-8000-000000000002', '2024-02-01', 'contract',  'active', now(), now()),
('30000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000001', 'EMP-0005', 'Eko Prasetyo',    'eko@acme.test',     '+6281200000005', 'male',   '2000-07-08', 'Tangerang',       'Siti P.',     '+6281100000005', 'mother',  '20000000-0000-4000-8000-000000000001', '21000000-0000-4000-8000-000000000002', '30000000-0000-4000-8000-000000000002', '2024-08-19', 'part_time', 'active', now(), now()),
('30000000-0000-4000-8000-000000000006', '10000000-0000-4000-8000-000000000001', 'EMP-0006', 'Fajar Nugroho',   'fajar@acme.test',   '+6281200000006', 'male',   '1994-01-17', 'Bekasi',          'Lina N.',     '+6281100000006', 'spouse',  '20000000-0000-4000-8000-000000000003', '21000000-0000-4000-8000-000000000004', '30000000-0000-4000-8000-000000000002', '2023-11-06', 'permanent', 'active', now(), now()),
('30000000-0000-4000-8000-000000000007', '10000000-0000-4000-8000-000000000001', 'EMP-0007', 'Gilang Ramadhan', 'gilang@acme.test',  '+6281200000007', 'male',   '1999-05-25', 'Bekasi',          'Dian R.',     '+6281100000007', 'sister',  '20000000-0000-4000-8000-000000000003', '21000000-0000-4000-8000-000000000004', '30000000-0000-4000-8000-000000000002', '2025-01-13', 'contract',  'active', now(), now()),
('30000000-0000-4000-8000-000000000008', '10000000-0000-4000-8000-000000000001', 'EMP-0008', 'Intan Permata',   'intan@acme.test',   '+6281200000008', 'female', '1997-03-09', 'Jakarta Barat',   'Joko P.',     '+6281100000008', 'father',  '20000000-0000-4000-8000-000000000001', '21000000-0000-4000-8000-000000000002', '30000000-0000-4000-8000-000000000002', '2025-04-07', 'permanent', 'active', now(), now());

-- Office staff -> Jakarta HQ, warehouse pickers -> Bekasi Warehouse.
INSERT INTO employee_work_location (id, tenant_id, employee_id, work_location_id, is_primary, created_at, updated_at)
SELECT gen_random_uuid()::text, e.tenant_id, e.id,
       CASE WHEN e.department_id = '20000000-0000-4000-8000-000000000003' THEN '22000000-0000-4000-8000-000000000002'
            ELSE '22000000-0000-4000-8000-000000000001' END,
       true, now(), now()
FROM employee e WHERE e.tenant_id = '10000000-0000-4000-8000-000000000001';

-- ---------- Logins (tenant users) ----------
INSERT INTO tenant_user (id, tenant_id, employee_id, email, full_name, password_hash, role, status, password_changed_at, created_at, updated_at) VALUES
('40000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', NULL,                                   'admin@acme.test',   'Andi Admin',    '$2a$10$jLbVHMRGUbzh5mEeYeeYQeHJVQIdznmJkaaNj2J2Mk776wU6n09oW', 'tenant_admin', 'active', now(), now(), now()),
('40000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000001', 'hr@acme.test',      'Hana Wijaya',   '$2a$10$jLbVHMRGUbzh5mEeYeeYQeHJVQIdznmJkaaNj2J2Mk776wU6n09oW', 'hr',           'active', now(), now(), now()),
('40000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000002', 'manager@acme.test', 'Budi Santoso',  '$2a$10$jLbVHMRGUbzh5mEeYeeYQeHJVQIdznmJkaaNj2J2Mk776wU6n09oW', 'manager',      'active', now(), now(), now()),
('40000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', 'citra@acme.test',   'Citra Lestari', '$2a$10$jLbVHMRGUbzh5mEeYeeYQeHJVQIdznmJkaaNj2J2Mk776wU6n09oW', 'employee',     'active', now(), now(), now()),
('40000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000006', 'fajar@acme.test',   'Fajar Nugroho', '$2a$10$jLbVHMRGUbzh5mEeYeeYQeHJVQIdznmJkaaNj2J2Mk776wU6n09oW', 'employee',     'active', now(), now(), now()),
('40000000-0000-4000-8000-000000000006', '10000000-0000-4000-8000-000000000002', NULL,                                   'owner@globex.test', 'Gita Owner',    '$2a$10$jLbVHMRGUbzh5mEeYeeYQeHJVQIdznmJkaaNj2J2Mk776wU6n09oW', 'tenant_admin', 'active', now(), now(), now());

-- ---------- Shifts, holidays, template ----------
INSERT INTO shift (id, tenant_id, code, name, start_time, end_time, break_minutes, color, is_active, created_at, updated_at) VALUES
('50000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'MORNING', 'Morning', '08:00', '17:00', 60, '#2563EB', true, now(), now()),
('50000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'EVENING', 'Evening', '14:00', '22:00', 30, '#F59E0B', true, now(), now()),
('50000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', 'NIGHT',   'Night',   '22:00', '06:00', 30, '#7C3AED', true, now(), now());

INSERT INTO public_holiday (id, tenant_id, holiday_date, name, created_at, updated_at) VALUES
('51000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '2026-12-24', 'Cuti Bersama Natal', now(), now()),
('51000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '2026-12-25', 'Hari Raya Natal',    now(), now()),
('51000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '2027-01-01', 'Tahun Baru Masehi',  now(), now());

INSERT INTO roster_template (id, tenant_id, name, description, cycle_days, created_at, updated_at) VALUES
('52000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '5-2 Office week', 'Mon-Fri morning, weekend off', 7, now(), now());
INSERT INTO roster_template_day (id, tenant_id, roster_template_id, day_index, assignment_type, shift_id, created_at, updated_at)
SELECT gen_random_uuid()::text, '10000000-0000-4000-8000-000000000001', '52000000-0000-4000-8000-000000000001', i,
       CASE WHEN i < 5 THEN 'shift' ELSE 'day_off' END,
       CASE WHEN i < 5 THEN '50000000-0000-4000-8000-000000000001' END, now(), now()
FROM generate_series(0, 6) AS i;

-- ---------- Roster 2026-11-23 .. 2026-12-13 ----------
-- Office (HR, manager, Citra, Intan): Morning Mon-Fri, off Sat-Sun.
-- Store (Dewi, Eko): Evening Mon-Thu + Sat, off Fri + Sun.
-- Warehouse (Fajar, Gilang): Night Mon-Fri, off Sat-Sun.
INSERT INTO roster_assignment (id, tenant_id, employee_id, work_date, assignment_type, shift_id, status, published_at, note, source, created_at, updated_at)
SELECT gen_random_uuid()::text, '10000000-0000-4000-8000-000000000001', g.emp, d::date,
       CASE WHEN extract(isodow FROM d)::int = ANY (g.days) THEN 'shift' ELSE 'day_off' END,
       CASE WHEN extract(isodow FROM d)::int = ANY (g.days) THEN g.shift END,
       CASE WHEN d < '2026-12-07' THEN 'published' ELSE 'draft' END,
       CASE WHEN d < '2026-12-07' THEN now() END,
       NULL, 'bulk', now(), now()
FROM generate_series('2026-11-23'::date, '2026-12-13'::date, interval '1 day') AS d
CROSS JOIN (VALUES
  ('30000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001', ARRAY[1,2,3,4,5]),
  ('30000000-0000-4000-8000-000000000002', '50000000-0000-4000-8000-000000000001', ARRAY[1,2,3,4,5]),
  ('30000000-0000-4000-8000-000000000003', '50000000-0000-4000-8000-000000000001', ARRAY[1,2,3,4,5]),
  ('30000000-0000-4000-8000-000000000008', '50000000-0000-4000-8000-000000000001', ARRAY[1,2,3,4,5]),
  ('30000000-0000-4000-8000-000000000004', '50000000-0000-4000-8000-000000000002', ARRAY[1,2,3,4,6]),
  ('30000000-0000-4000-8000-000000000005', '50000000-0000-4000-8000-000000000002', ARRAY[1,2,3,4,6]),
  ('30000000-0000-4000-8000-000000000006', '50000000-0000-4000-8000-000000000003', ARRAY[1,2,3,4,5]),
  ('30000000-0000-4000-8000-000000000007', '50000000-0000-4000-8000-000000000003', ARRAY[1,2,3,4,5])
) AS g(emp, shift, days);

-- ---------- Attendance history: last week (2026-11-23 .. 2026-11-27), office staff ----------
-- In range, auto-approved. Citra is 25 min late on Wednesday; Intan leaves 40 min early on Friday.
INSERT INTO attendance_event (id, tenant_id, employee_id, event_type, source, work_date, occurred_at, server_received_at, is_offline,
                              latitude, longitude, accuracy_meters, work_location_id, distance_meters, in_range, is_mock_location,
                              is_low_accuracy, device_id, status, auto_approved, flags, created_at, updated_at)
SELECT gen_random_uuid()::text, '10000000-0000-4000-8000-000000000001', e.emp, t.typ, 'mobile', d::date,
       ts, ts, false, -6.20885, 106.84565, 12, '22000000-0000-4000-8000-000000000001', 7.8, true, false, false,
       'seed-device', 'approved', true, '', ts, ts
FROM generate_series('2026-11-23'::date, '2026-11-27'::date, interval '1 day') AS d
CROSS JOIN (VALUES ('30000000-0000-4000-8000-000000000001'), ('30000000-0000-4000-8000-000000000002'),
                   ('30000000-0000-4000-8000-000000000003'), ('30000000-0000-4000-8000-000000000008')) AS e(emp)
CROSS JOIN (VALUES ('clock_in'), ('clock_out')) AS t(typ)
CROSS JOIN LATERAL (SELECT ((d::date + CASE
       WHEN t.typ = 'clock_in'  AND e.emp = '30000000-0000-4000-8000-000000000003' AND d::date = '2026-11-25' THEN time '08:25'
       WHEN t.typ = 'clock_in'  THEN time '07:52'
       WHEN e.emp = '30000000-0000-4000-8000-000000000008' AND d::date = '2026-11-27' THEN time '16:20'
       ELSE time '17:06' END) AT TIME ZONE 'Asia/Jakarta') AS ts) AS x
-- Citra has no clock-out on Friday: see her correction request below.
WHERE NOT (e.emp = '30000000-0000-4000-8000-000000000003' AND d::date = '2026-11-27' AND t.typ = 'clock_out');

-- ---------- Approval inbox items ----------
-- Fajar clocked in 9 km from the Bekasi geofence last Thursday night -> pending approval.
INSERT INTO attendance_event (id, tenant_id, employee_id, event_type, source, work_date, occurred_at, server_received_at, is_offline,
                              latitude, longitude, accuracy_meters, work_location_id, distance_meters, in_range, is_mock_location,
                              is_low_accuracy, device_id, reason, status, auto_approved, flags, created_at, updated_at) VALUES
('60000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000006', 'clock_in', 'mobile',
 '2026-11-26', '2026-11-26 21:55+07', '2026-11-26 21:55+07', false, -6.2250, 106.9000, 20, '22000000-0000-4000-8000-000000000002', 8452,
 false, false, false, 'seed-device', 'Picking up stock at the supplier before the shift', 'pending', false, 'out_of_range',
 '2026-11-26 21:55+07', '2026-11-26 21:55+07'),
-- Gilang: low GPS accuracy -> pending approval.
('60000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000007', 'clock_in', 'mobile',
 '2026-11-27', '2026-11-27 21:58+07', '2026-11-27 21:58+07', false, -6.2390, 106.9760, 180, '22000000-0000-4000-8000-000000000002', 85,
 true, false, true, 'seed-device', 'GPS weak inside the warehouse', 'pending', false, 'low_accuracy',
 '2026-11-27 21:58+07', '2026-11-27 21:58+07');

-- Citra forgot to clock out last Friday -> pending correction request.
INSERT INTO attendance_correction (id, tenant_id, employee_id, work_date, event_type, requested_at, reason, status, created_at, updated_at) VALUES
('61000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', '2026-11-27',
 'clock_out', '2026-11-27 17:05+07', 'Forgot to clock out, phone battery died', 'pending', now(), now());

-- =====================================================================================
-- ---------- Leave (PRD 3.5; tables from migrations 000022-000025) ----------
-- ACME only. Leave types, 2026 balances for every ACME employee, and a few requests in every
-- state. Balances are computed from the seeded requests, so used/pending always agree with them.
-- Citra: approved annual leave 14-16 Dec. Fajar: pending annual leave 21-23 Dec (approver: Budi).
-- Budi (manager): pending annual leave 28-30 Dec (approver: HR or tenant admin). Dewi: rejected.
-- Eko: approved unpaid day on 26 Nov (shows as on_leave in attendance). Gilang: approved half day.
-- =====================================================================================
INSERT INTO leave_type (id, tenant_id, code, name, description, is_paid, default_annual_quota, requires_attachment, allow_half_day, is_active, created_at, updated_at) VALUES
('70000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'ANNUAL', 'Annual leave', 'Paid yearly leave',                  true,  12, false, true,  true, now(), now()),
('70000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'SICK',   'Sick leave',   'Paid; medical certificate required', true,  12, true,  false, true, now(), now()),
('70000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', 'UNPAID', 'Unpaid leave', 'No pay, no balance',                  false, 0,  false, true,  true, now(), now());

INSERT INTO leave_request (id, tenant_id, employee_id, leave_type_id, start_date, end_date, start_half_day, end_half_day, days, uses_balance,
                           reason, status, reviewed_by, reviewed_at, review_note, created_at, updated_at) VALUES
('71000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', '70000000-0000-4000-8000-000000000001',
 '2026-12-14', '2026-12-16', false, false, 3, true,  'Family wedding in Yogyakarta', 'approved', '40000000-0000-4000-8000-000000000003', '2026-11-26 10:00+07', 'Enjoy', '2026-11-25 09:00+07', '2026-11-26 10:00+07'),
('71000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000006', '70000000-0000-4000-8000-000000000001',
 '2026-12-21', '2026-12-23', false, false, 3, true,  'Year-end trip', 'pending', NULL, NULL, NULL, '2026-11-27 14:00+07', '2026-11-27 14:00+07'),
('71000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000002', '70000000-0000-4000-8000-000000000001',
 '2026-12-28', '2026-12-30', false, false, 3, true,  'Rest between the holidays', 'pending', NULL, NULL, NULL, '2026-11-28 09:30+07', '2026-11-28 09:30+07'),
('71000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000004', '70000000-0000-4000-8000-000000000001',
 '2026-12-08', '2026-12-09', false, false, 2, true,  'Short break', 'rejected', '40000000-0000-4000-8000-000000000003', '2026-11-27 16:00+07', 'Peak store season, please pick other dates', '2026-11-27 11:00+07', '2026-11-27 16:00+07'),
('71000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000005', '70000000-0000-4000-8000-000000000003',
 '2026-11-26', '2026-11-26', false, false, 1, false, 'Personal errand', 'approved', '40000000-0000-4000-8000-000000000003', '2026-11-24 15:00+07', NULL, '2026-11-24 10:00+07', '2026-11-24 15:00+07'),
('71000000-0000-4000-8000-000000000006', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000007', '70000000-0000-4000-8000-000000000001',
 '2026-12-02', '2026-12-02', true,  false, 0.5, true, 'Bank appointment', 'approved', '40000000-0000-4000-8000-000000000003', '2026-11-28 08:00+07', NULL, '2026-11-27 17:00+07', '2026-11-28 08:00+07');

-- Counted working days: weekdays only, public holidays skipped, 0.5 for the half day.
INSERT INTO leave_request_day (id, tenant_id, leave_request_id, employee_id, leave_type_id, leave_date, units, created_at, updated_at)
SELECT gen_random_uuid()::text, r.tenant_id, r.id, r.employee_id, r.leave_type_id, g.d::date,
       CASE WHEN (g.d::date = r.start_date AND r.start_half_day) OR (g.d::date = r.end_date AND r.end_half_day) THEN 0.5 ELSE 1 END,
       now(), now()
FROM leave_request r
CROSS JOIN LATERAL generate_series(r.start_date, r.end_date, interval '1 day') AS g(d)
WHERE r.tenant_id = '10000000-0000-4000-8000-000000000001'
  AND extract(isodow FROM g.d)::int BETWEEN 1 AND 5
  AND NOT EXISTS (SELECT 1 FROM public_holiday h WHERE h.tenant_id = r.tenant_id AND h.holiday_date = g.d::date);

-- 2026 balances: default quota of every balance-tracked type for every ACME employee, with used
-- (approved) and pending (pending) taken from the requests above.
INSERT INTO leave_balance (id, tenant_id, employee_id, leave_type_id, balance_year, entitlement, used, pending, note, created_at, updated_at)
SELECT gen_random_uuid()::text, e.tenant_id, e.id, t.id, 2026, t.default_annual_quota,
       COALESCE((SELECT sum(r.days) FROM leave_request r WHERE r.employee_id = e.id AND r.leave_type_id = t.id AND r.uses_balance
                   AND r.status = 'approved' AND r.start_date >= '2026-01-01' AND r.start_date < '2027-01-01'), 0),
       COALESCE((SELECT sum(r.days) FROM leave_request r WHERE r.employee_id = e.id AND r.leave_type_id = t.id AND r.uses_balance
                   AND r.status = 'pending' AND r.start_date >= '2026-01-01' AND r.start_date < '2027-01-01'), 0),
       'Seeded default annual quota', now(), now()
FROM employee e
JOIN leave_type t ON t.tenant_id = e.tenant_id AND t.is_paid AND t.default_annual_quota > 0
WHERE e.tenant_id = '10000000-0000-4000-8000-000000000001';

-- =====================================================================================
-- ---------- Overtime (PRD 3.6; tables from migrations 000026-000027) ----------
-- ACME only. Rules plus requests in every state for the seed week (Mon 2026-11-30 .. Sun 2026-12-06,
-- Asia/Jakarta). Rules: min 30 min, max 4 h/day and 40 h/month, paid time rounded down to 15 min.
-- Citra: approved request Tue 1 Dec 17:00-19:00 (120 min) and Thu 3 Dec 17:00-18:20 (80 min, paid 75);
--        a cancelled request on Fri 4 Dec.
-- Intan: pending CLAIM Tue 1 Dec 17:00-18:50 (110 min, paid 105), backed by the clock events inserted
--        below (clock-out 19:02, so 122 min were worked after the 17:00 shift end).
-- Eko: pending request Thu 3 Dec 22:00-00:30 (cross-midnight, 150 min); approver: Budi.
-- Dewi: rejected request Wed 2 Dec. Gilang: approved request on his day off, Sat 5 Dec 08:00-12:00,
--        approved by HR. Budi (manager): pending request Wed 2 Dec; approver: HR or tenant admin.
-- December summary: Citra 195 paid min (2 requests), Gilang 240 paid min.
-- =====================================================================================
INSERT INTO overtime_rule (id, tenant_id, min_duration_minutes, max_hours_per_day, max_hours_per_month, rounding_minutes, rounding_mode, created_at, updated_at) VALUES
('73000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 30, 4, 40, 15, 'down', now(), now());

-- Clock events that back Intan's pending claim (in range, auto-approved, like the attendance history above).
INSERT INTO attendance_event (id, tenant_id, employee_id, event_type, source, work_date, occurred_at, server_received_at, is_offline,
                              latitude, longitude, accuracy_meters, work_location_id, distance_meters, in_range, is_mock_location,
                              is_low_accuracy, device_id, status, auto_approved, flags, created_at, updated_at) VALUES
(gen_random_uuid()::text, '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000008', 'clock_in',  'mobile', '2026-12-01',
 '2026-12-01 07:55+07', '2026-12-01 07:55+07', false, -6.20885, 106.84565, 12, '22000000-0000-4000-8000-000000000001', 7.8, true, false, false,
 'seed-device', 'approved', true, '', '2026-12-01 07:55+07', '2026-12-01 07:55+07'),
(gen_random_uuid()::text, '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000008', 'clock_out', 'mobile', '2026-12-01',
 '2026-12-01 19:02+07', '2026-12-01 19:02+07', false, -6.20885, 106.84565, 12, '22000000-0000-4000-8000-000000000001', 7.8, true, false, false,
 'seed-device', 'approved', true, '', '2026-12-01 19:02+07', '2026-12-01 19:02+07');

INSERT INTO overtime_request (id, tenant_id, employee_id, source, work_date, start_at, end_at, minutes, paid_minutes, verified_minutes, reason,
                              status, reviewed_by, reviewed_at, review_note, cancelled_by, cancelled_at, cancel_note, created_at, updated_at) VALUES
('74000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', 'request', '2026-12-01',
 '2026-12-01 17:00+07', '2026-12-01 19:00+07', 120, 120, NULL, 'Month-end stock count', 'approved',
 '40000000-0000-4000-8000-000000000003', '2026-11-30 11:00+07', 'Approved', NULL, NULL, NULL, '2026-11-30 09:00+07', '2026-11-30 11:00+07'),
('74000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', 'request', '2026-12-03',
 '2026-12-03 17:00+07', '2026-12-03 18:20+07', 80, 75, NULL, 'Prepare the year-end report', 'approved',
 '40000000-0000-4000-8000-000000000003', '2026-12-01 09:30+07', NULL, NULL, NULL, NULL, '2026-12-01 08:45+07', '2026-12-01 09:30+07'),
('74000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', 'request', '2026-12-04',
 '2026-12-04 17:00+07', '2026-12-04 19:00+07', 120, 120, NULL, 'Vendor call with another time zone', 'cancelled',
 NULL, NULL, NULL, '40000000-0000-4000-8000-000000000004', '2026-12-02 08:00+07', 'The call moved to office hours', '2026-12-01 08:50+07', '2026-12-02 08:00+07'),
('74000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000008', 'claim', '2026-12-01',
 '2026-12-01 17:00+07', '2026-12-01 18:50+07', 110, 105, 122, 'Closing the monthly books', 'pending',
 NULL, NULL, NULL, NULL, NULL, NULL, '2026-12-02 08:10+07', '2026-12-02 08:10+07'),
('74000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000005', 'request', '2026-12-03',
 '2026-12-03 22:00+07', '2026-12-04 00:30+07', 150, 150, NULL, 'Stock take after the store closes', 'pending',
 NULL, NULL, NULL, NULL, NULL, NULL, '2026-12-02 10:00+07', '2026-12-02 10:00+07'),
('74000000-0000-4000-8000-000000000006', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000004', 'request', '2026-12-02',
 '2026-12-02 22:00+07', '2026-12-02 23:00+07', 60, 60, NULL, 'Window display change', 'rejected',
 '40000000-0000-4000-8000-000000000003', '2026-12-01 16:00+07', 'No overtime budget for store staff this week', NULL, NULL, NULL, '2026-12-01 11:00+07', '2026-12-01 16:00+07'),
('74000000-0000-4000-8000-000000000007', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000007', 'request', '2026-12-05',
 '2026-12-05 08:00+07', '2026-12-05 12:00+07', 240, 240, NULL, 'Receive the Saturday inbound shipment', 'approved',
 '40000000-0000-4000-8000-000000000002', '2026-12-03 10:00+07', 'Approved by HR', NULL, NULL, NULL, '2026-12-03 09:00+07', '2026-12-03 10:00+07'),
('74000000-0000-4000-8000-000000000008', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000002', 'request', '2026-12-02',
 '2026-12-02 17:00+07', '2026-12-02 18:00+07', 60, 60, NULL, 'Review the store rosters before the holidays', 'pending',
 NULL, NULL, NULL, NULL, NULL, NULL, '2026-12-01 14:00+07', '2026-12-01 14:00+07');

-- ---------- Notifications (in-app center) and location consent ----------
-- Sample inbox of the ACME demo users. data holds deep-link ids only. Re-running is harmless (ON CONFLICT on the id).
INSERT INTO notification (id, tenant_id, user_id, type, title, body, data, read_at, created_at, updated_at) VALUES
('75000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '40000000-0000-4000-8000-000000000004', 'leave.reviewed',
 'Leave approved', 'Your leave request was approved.', '{"id":"71000000-0000-4000-8000-000000000001"}', NULL, '2026-12-03 09:00+07', '2026-12-03 09:00+07'),
('75000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '40000000-0000-4000-8000-000000000004', 'roster.published',
 'Roster published', 'Your roster for next week is available.', '{}', '2026-12-02 10:00+07', '2026-12-02 09:00+07', '2026-12-02 10:00+07'),
('75000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '40000000-0000-4000-8000-000000000002', 'overtime.submitted',
 'Overtime request', 'Fajar Nugroho requested overtime on 2026-12-03.', '{"id":"74000000-0000-4000-8000-000000000005","employeeId":"30000000-0000-4000-8000-000000000006"}', NULL, '2026-12-02 10:00+07', '2026-12-02 10:00+07'),
('75000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', '40000000-0000-4000-8000-000000000003', 'overtime.submitted',
 'Overtime request', 'Fajar Nugroho requested overtime on 2026-12-03.', '{"id":"74000000-0000-4000-8000-000000000005","employeeId":"30000000-0000-4000-8000-000000000006"}', NULL, '2026-12-02 10:00+07', '2026-12-02 10:00+07')
ON CONFLICT (id) DO NOTHING;

-- Citra accepted the location consent; Fajar has not (try tenant.requireLocationConsent=true with his account).
INSERT INTO consent_record (id, tenant_id, user_id, employee_id, kind, policy_version, accepted_at, ip, created_at, updated_at) VALUES
('76000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '40000000-0000-4000-8000-000000000004', '30000000-0000-4000-8000-000000000003',
 'location', '2026-12', '2026-11-30 07:30+07', '127.0.0.1', '2026-11-30 07:30+07', '2026-11-30 07:30+07')
ON CONFLICT (id) DO NOTHING;

-- ---------- Payroll (stages 1-2): settings, components, salaries, pay items ----------
-- DEV ONLY demo salaries for the ACME employees. No payroll run is seeded: create one with
-- POST /api/v1/payroll/runs {"period":"2026-11"} then /calculate.
INSERT INTO payroll_setting (id, tenant_id, pay_day, working_day_basis, fixed_working_days, overtime_divisor,
                             overtime_first_hour_percent, overtime_next_hour_percent, deduct_unpaid_leave, deduct_absent, created_at, updated_at) VALUES
('78000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 25, 'roster', 22, 173, 150, 200, true, true, now(), now());

INSERT INTO pay_component (id, tenant_id, code, name, kind, calc, default_amount, default_percent, taxable, active, created_at, updated_at) VALUES
('79000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'MEAL',      'Meal allowance',      'earning',   'fixed',           500000, 0, true,  true, now(), now()),
('79000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'TRANSPORT', 'Transport allowance', 'earning',   'fixed',           300000, 0, false, true, now(), now()),
('79000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', 'POSITION',  'Position allowance',  'earning',   'percent_of_base', 0,      10, true,  true, now(), now()),
('79000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', 'LOAN',      'Employee loan',       'deduction', 'fixed',           250000, 0, false, true, now(), now());

INSERT INTO employee_salary (id, tenant_id, employee_id, base_salary, effective_from, note, created_by, created_at, updated_at) VALUES
('77000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000001', 15000000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000002', 18000000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', 6500000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000004', 6000000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000005', 5500000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000006', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000006', 5200000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000007', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000007', 5200000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000008', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000008', 6200000, '2026-01-01', 'Seed: initial salary', NULL, now(), now()),
('77000000-0000-4000-8000-000000000101', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000008', 6900000, '2026-07-01', 'Seed: mid-year raise', NULL, now(), now());

-- Everyone gets meal + transport; the managers (EMP-0001, EMP-0002) a position allowance; Fajar a loan repayment.
INSERT INTO employee_pay_item (id, tenant_id, employee_id, component_id, amount, percent, effective_from, effective_to, created_at, updated_at)
SELECT 'c' || substr(md5(e.id || c.id), 2, 7) || '-0000-4000-8000-' || substr(md5(c.id || e.id), 1, 12), e.tenant_id, e.id, c.id, NULL, NULL, '2026-01-01', NULL, now(), now()
FROM employee e JOIN pay_component c ON c.tenant_id = e.tenant_id
WHERE e.tenant_id = '10000000-0000-4000-8000-000000000001' AND c.code IN ('MEAL', 'TRANSPORT');
INSERT INTO employee_pay_item (id, tenant_id, employee_id, component_id, amount, percent, effective_from, effective_to, created_at, updated_at) VALUES
('7a000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000001', '79000000-0000-4000-8000-000000000003', NULL, NULL, '2026-01-01', NULL, now(), now()),
('7a000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000002', '79000000-0000-4000-8000-000000000003', NULL, 12.5, '2026-01-01', NULL, now(), now()),
('7a000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000006', '79000000-0000-4000-8000-000000000004', 300000, NULL, '2026-11-01', '2027-04-30', now(), now());

-- DEV ONLY fake bank accounts (made-up numbers) so the bank transfer file has rows. Employee 8 (EMP-0008) has none on purpose: it shows up as "no_bank_account" in the bank file summary.
INSERT INTO employee_bank_account (id, tenant_id, employee_id, bank_name, bank_code, account_number, account_holder, created_by, created_at, updated_at)
SELECT '7b000000-0000-4000-8000-00000000000' || right(e.id, 1), e.tenant_id, e.id, b.bank_name, b.bank_code, b.account_number, e.full_name, NULL, now(), now()
FROM employee e
JOIN (VALUES ('30000000-0000-4000-8000-000000000001', 'BCA',     '014', '0011223341'),
             ('30000000-0000-4000-8000-000000000002', 'Mandiri', '008', '1230099887766'),
             ('30000000-0000-4000-8000-000000000003', 'BNI',     '009', '0456789012'),
             ('30000000-0000-4000-8000-000000000004', 'BRI',     '002', '012301009988776'),
             ('30000000-0000-4000-8000-000000000005', 'BCA',     '014', '0011223357'),
             ('30000000-0000-4000-8000-000000000006', 'Mandiri', '008', '1230099887788'),
             ('30000000-0000-4000-8000-000000000007', 'BNI',     '009', '0456789034')
     ) AS b(employee_id, bank_name, bank_code, account_number) ON b.employee_id = e.id
WHERE e.tenant_id = '10000000-0000-4000-8000-000000000001';

-- ---------- Payroll stage 4: tax profiles and a SAMPLE TER table (DEV ONLY) ----------
-- Statutory calculation stays OFF: the statutory_setting row (switch, BPJS rates, progressive brackets, PTKP) is created by
-- the API on the first read of GET /api/v1/payroll/statutory/settings, with statutoryEnabled=false and everything flagged
-- needsVerification. A tenant admin switches it on with PUT /payroll/statutory/settings and confirms with POST /payroll/statutory/confirm.
-- The tax numbers below are made up. The TER rows are a FICTIONAL SAMPLE (same shape as db/seed/ter_table_SAMPLE_UNVERIFIED.csv),
-- NOT the official PMK 168/2023 table: never load them into a real tenant, import the official table instead.
-- Employee 3 and 7 have no tax number (non-NPWP surcharge in the annual calculation), 5 is not enrolled in JHT / JP and has PPh 21 switched off.
INSERT INTO employee_tax_profile (id, tenant_id, employee_id, ptkp_status, tax_number, tax_enabled, bpjs_kesehatan, bpjs_jht, bpjs_jp, created_at, updated_at) VALUES
('7c000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000001', 'K/1', '099999900000001', true, true, true, true, now(), now()),
('7c000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000002', 'K/2', '099999900000002', true, true, true, true, now(), now()),
('7c000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000003', 'TK/0', '', true, true, true, true, now(), now()),
('7c000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000004', 'TK/0', '099999900000004', true, true, true, true, now(), now()),
('7c000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000005', 'TK/0', '099999900000005', false, true, false, false, now(), now()),
('7c000000-0000-4000-8000-000000000006', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000006', 'K/1', '099999900000006', true, true, true, true, now(), now()),
('7c000000-0000-4000-8000-000000000007', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000007', 'TK/1', '', true, true, true, true, now(), now()),
('7c000000-0000-4000-8000-000000000008', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000008', 'TK/0', '099999900000008', true, true, true, false, now(), now());

INSERT INTO statutory_ter_rate (id, tenant_id, category, effective_from, sort_order, lower_bound, upper_bound, rate_percent, needs_verification, created_at, updated_at) VALUES
('7e000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 'A', '2026-01-01', 0, 0, 5400000, 0, true, now(), now()),
('7e000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 'A', '2026-01-01', 1, 5400001, 10000000, 1, true, now(), now()),
('7e000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000001', 'A', '2026-01-01', 2, 10000001, 20000000, 2, true, now(), now()),
('7e000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000001', 'A', '2026-01-01', 3, 20000001, 35000000, 3.5, true, now(), now()),
('7e000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000001', 'A', '2026-01-01', 4, 35000001, NULL, 5, true, now(), now()),
('7e000000-0000-4000-8000-000000000006', '10000000-0000-4000-8000-000000000001', 'B', '2026-01-01', 0, 0, 6200000, 0, true, now(), now()),
('7e000000-0000-4000-8000-000000000007', '10000000-0000-4000-8000-000000000001', 'B', '2026-01-01', 1, 6200001, 12000000, 1, true, now(), now()),
('7e000000-0000-4000-8000-000000000008', '10000000-0000-4000-8000-000000000001', 'B', '2026-01-01', 2, 12000001, 25000000, 2.5, true, now(), now()),
('7e000000-0000-4000-8000-000000000009', '10000000-0000-4000-8000-000000000001', 'B', '2026-01-01', 3, 25000001, NULL, 4.5, true, now(), now()),
('7e000000-0000-4000-8000-000000000010', '10000000-0000-4000-8000-000000000001', 'C', '2026-01-01', 0, 0, 6600000, 0, true, now(), now()),
('7e000000-0000-4000-8000-000000000011', '10000000-0000-4000-8000-000000000001', 'C', '2026-01-01', 1, 6600001, 15000000, 1.5, true, now(), now()),
('7e000000-0000-4000-8000-000000000012', '10000000-0000-4000-8000-000000000001', 'C', '2026-01-01', 2, 15000001, NULL, 4, true, now(), now());

-- ---------- Billing (SaaS invoices; FAKE amounts and bank details) ----------
-- Price book: STARTER 500.000/month (10 employees included, 25.000 per extra), BUSINESS 2.000.000/month
-- (25 included, 15.000 per extra). ACME is on BUSINESS, billed monthly with 11% VAT on: INV-2026-000001 (November)
-- is paid, INV-2026-000002 (December) is issued and due on 2026-12-15, so it turns overdue tomorrow in the seed week.
-- GLOBEX has no subscription (still on trial), so generate-all skips it.
INSERT INTO billing_setting (id, seller_name, seller_address, seller_tax_id, bank_name, bank_account_number, bank_account_holder,
                             payment_instructions, tax_enabled, tax_percent, due_days, invoice_prefix, created_at, updated_at) VALUES
('b1000000-0000-4000-8000-000000000001', 'PT siHR Teknologi Indonesia', 'Gedung Demo Lt. 5, Jl. Contoh No. 1, Jakarta Selatan', '00.000.000.0-000.000',
 'Bank Demo', '000-000-0000', 'PT siHR Teknologi Indonesia', 'Transfer the total to the account above and quote the invoice number as the reference.',
 true, 11, 14, 'INV', now(), now());

INSERT INTO plan_price (id, plan_id, currency, monthly_price, annual_price, per_employee_price, included_employees, effective_from, note, created_by, created_at, updated_at) VALUES
('b2000000-0000-4000-8000-000000000001', '00000000-0000-4000-8000-000000000101', 'IDR',  500000,  5000000, 25000, 10, '2026-01-01', 'Seed: 2026 list price', '00000000-0000-4000-8000-000000000002', now(), now()),
('b2000000-0000-4000-8000-000000000002', '00000000-0000-4000-8000-000000000102', 'IDR', 2000000, 20000000, 15000, 25, '2026-01-01', 'Seed: 2026 list price', '00000000-0000-4000-8000-000000000002', now(), now()),
('b2000000-0000-4000-8000-000000000003', '00000000-0000-4000-8000-000000000102', 'IDR', 2200000, 22000000, 15000, 25, '2027-01-01', 'Seed: 2027 price (future version)', '00000000-0000-4000-8000-000000000002', now(), now());

INSERT INTO tenant_subscription (id, tenant_id, plan_id, billing_cycle, start_date, next_invoice_date, status, custom_monthly_price,
                                 discount_percent, discount_reason, trial_ends_at, created_at, updated_at) VALUES
('b3000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '00000000-0000-4000-8000-000000000102', 'monthly',
 '2026-11-01', '2027-01-01', 'active', NULL, 0, NULL, NULL, now(), now());

INSERT INTO invoice (id, number, tenant_id, subscription_id, source, status, period_start, period_end, issue_date, due_date, currency,
                     subtotal, tax_percent, tax_amount, total, amount_paid, paid_at, notes, company_name, company_code, company_address,
                     issued_at, issued_by, created_by, created_at, updated_at) VALUES
('b4000000-0000-4000-8000-000000000001', 'INV-2026-000001', '10000000-0000-4000-8000-000000000001', 'b3000000-0000-4000-8000-000000000001', 'generated', 'paid',
 '2026-11-01', '2026-11-30', '2026-11-01', '2026-11-15', 'IDR', 2000000, 11, 220000, 2220000, 2220000, '2026-11-10 10:00+07', 'Seed: paid invoice',
 'PT Acme Indonesia Tbk', 'ACME', 'Jl. Jend. Sudirman Kav. 52, Jakarta Pusat', '2026-11-01 09:00+07', '00000000-0000-4000-8000-000000000002', '00000000-0000-4000-8000-000000000002',
 '2026-11-01 08:30+07', '2026-11-10 10:00+07'),
('b4000000-0000-4000-8000-000000000002', 'INV-2026-000002', '10000000-0000-4000-8000-000000000001', 'b3000000-0000-4000-8000-000000000001', 'generated', 'issued',
 '2026-12-01', '2026-12-31', '2026-12-01', '2026-12-15', 'IDR', 2000000, 11, 220000, 2220000, 0, NULL, 'Seed: issued, unpaid invoice',
 'PT Acme Indonesia Tbk', 'ACME', 'Jl. Jend. Sudirman Kav. 52, Jakarta Pusat', '2026-12-01 09:00+07', '00000000-0000-4000-8000-000000000002', '00000000-0000-4000-8000-000000000002',
 '2026-12-01 08:30+07', '2026-12-01 09:00+07');

INSERT INTO invoice_line (id, invoice_id, tenant_id, position, kind, description, quantity, unit_price, amount, created_at, updated_at) VALUES
('b5000000-0000-4000-8000-000000000001', 'b4000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 1, 'plan', 'Business plan - monthly (2026-11-01 to 2026-11-30)', 1, 2000000, 2000000, now(), now()),
('b5000000-0000-4000-8000-000000000002', 'b4000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000001', 1, 'plan', 'Business plan - monthly (2026-12-01 to 2026-12-31)', 1, 2000000, 2000000, now(), now());

INSERT INTO invoice_payment (id, invoice_id, tenant_id, amount, paid_at, method, reference, note, recorded_by, created_at, updated_at) VALUES
('b6000000-0000-4000-8000-000000000001', 'b4000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', 2220000, '2026-11-10 10:00+07', 'bank_transfer',
 'TRX-DEMO-0001', 'Seed: confirmed transfer', '00000000-0000-4000-8000-000000000002', now(), now());

INSERT INTO invoice_counter (id, year, last_number, created_at, updated_at) VALUES
('b7000000-0000-4000-8000-000000000001', 2026, 2, now(), now());

COMMIT;
