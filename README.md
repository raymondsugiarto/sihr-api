# HR SaaS API (MVP backend)

Go backend for the HR SaaS MVP described in `../PRD.md`, covering **3.1 Multi-tenancy & Platform**,
**3.2 Employee Information**, **3.3 Attendance (GPS + Approval)**, **3.4 Roster**, **3.5 Leave** and
**3.6 Overtime**, under the
constraints of 3.8 (two portals), 3.9 (company-code tenant login) and 4 (UTC, security).

Stack (per the team `backend` and `database` standards): Go 1.26, Fiber v3, `log/slog`,
go-playground/validator, viper, Cobra, GORM + PostgreSQL, golang-migrate. The code is organised by
module (handler → service → repository), all responses use the JSON envelope, and DTOs are
`<Action><Entity>Input` / `<Entity>Output`.

## Layout

```
cmd/server/main.go            entrypoint (Cobra root only)
config/                       typed config + loader; example/*.yml (tracked), resources/*.yml (per machine)
db/migrations/postgres/       31 DDL-only migrations (one table each), embedded via db/embed.go
internal/
  app/                        Fiber app, middleware chain, error handler, health probes, HTTP tests
  apperror/ response/ pagination/ validator/ logger/
  authn/                      JWT issuers (per portal), bcrypt, opaque tokens, refresh-token store, auth middleware
  tenancy/                    Principal, fixed roles, tenant-in-context (fail-closed)
  database/                   GORM open, migrator, Transactor, tenant scope + CRUD helpers, dbtest (dry-run SQL capture)
  civil/                      Date / TimeOfDay values (tenant-local calendar values)
  geo/                        Haversine distance and geofence matching
  ratelimit/                  fixed-window limiter (login, sign-up, password reset)
  notify/                     Notifier port, log/no-op notifiers, FCM (HTTP v1) push sender, SMTP email sender
  storage/                    object-storage port + local-disk driver (no delete by design)
  reqmeta/                    request ID / IP / user agent in context (audit, sessions)
  export/                     shared table writer: CSV (UTF-8 BOM, formula-injection safe) and XLSX
  cli/                        serve, db migrate, platform create-user
  module/
    tenant/                   sign-up, company profile, settings, plans, tenant lifecycle (SaaS Admin)
    auth/                     tenant-user login, refresh, invite, reset, user admin, device binding
    platform/                 SaaS staff accounts, platform login, platform audit log
    audit/                    tenant audit trail
    organization/             departments, job positions, work locations (geofence)
    employee/                 employees, work-location links, CSV import/export, self-service, documents
    roster/                   shifts, assignments, templates, holidays, publish, views, warnings
    attendance/               clock in/out, approval, corrections, day summaries, CSV export
    leave/                    leave types, balances, requests, approval, calendar + balance report, roster/attendance hook
    overtime/                 overtime rules, requests + claims, approval, monthly summary + CSV
    notification/             in-app notification center, push device tokens, the Dispatcher (store + FCM + SMTP)
    consent/                  privacy consent records (location) and the clock-in consent gate
    approval/                 unified approval inbox + pending counts (read-only)
    report/                   read-only dashboard, attendance/leave summaries, headcount, CSV/XLSX exports
    payroll/                  pay setup (components, salary history, pay items, settings) and pay runs with payslip snapshots
    isolation_test.go         cross-module tenant isolation tests against the real repositories
```

## Running

Requirements: Go 1.26 (the module pins `go 1.26.1`; with `GOTOOLCHAIN=auto` an older `go` downloads it)
and PostgreSQL 14+.

```bash
cp .env.example .env                      # optional; set DATABASE_MAIN_PASSWORD, JWT secrets
createdb hr                               # once
make migrate-up                           # or rely on database.main.autoMigrate=true at serve
make seed-plans                           # plan catalog + launch prices; idempotent, run on every deploy
printf '%s\n' 'S3cure-pass1' | make platform-user email=ops@example.com name="Ops" role=super_admin
make run                                  # serves :8080, /healthz, /readyz, /api/v1/...
make test                                 # go test -race ./...
```

Then: `POST /api/v1/tenants/signup` creates a tenant on trial plus its tenant admin; log in with
`POST /api/v1/auth/login {companyCode, email, password}`.

### Configuration

All config comes from `config.Load()`: shell env → `.env` → `config/resources/*.yml`
(`CONFIG_DIR=example` reads the tracked templates; `CONFIG_PATH=/dir` any directory). Env keys are
the YAML path upper-cased with `_`: `auth.merchant.jwtSecret` → `AUTH_MERCHANT_JWTSECRET`.

| File | Keys |
|---|---|
| `server.yml` | listener, timeouts, body limit, CORS allowlist (Merchant + SaaS Admin portals) |
| `logger.yml` | level, format |
| `database.yml` | PostgreSQL connection, schema, `autoMigrate` |
| `auth.yml` | per-portal JWT secret / access TTL / refresh TTL, invite + reset TTL, rate limits, `merchantAppUrl` for links; platform only: `totpKey` (env `AUTH_PLATFORM_TOTPKEY`), `requireTwoFactor`, `ipAllowlist` |
| `tenant.yml` | trial days, trial employee cap, default timezone/locale, reserved codes, import row cap, `sessionCheck`, `offlineMaxAge`, `requireLocationConsent` (default `false`: when `true`, clock-in/out answers 403 `LOCATION_CONSENT_REQUIRED` until the employee accepted the `location` consent) |
| `notification.yml` | `driver: log` (base: log + in-app center, always on), `logLinks` (dev only, refused in production); `fcm.enabled/projectId/credentialsFile` (push, off by default); `smtp.enabled/host/port/username/password/from/startTls` (email, off by default) |
| `storage.yml` | `driver: local`, `localRoot`, `maxUploadBytes` |
| `leave.yml` | `backdateDays` (how far in the past a request may start, default 7), `maxRangeDays` (longest request, default 366) |
| `overtime.yml` | `requestAheadDays` (how far ahead a pre-approval request may be, default 60), `claimBackDays` (how far back a claim may reach, default 7) |

Secrets (`DATABASE_MAIN_PASSWORD`, `AUTH_MERCHANT_JWTSECRET`, `AUTH_PLATFORM_JWTSECRET`, `NOTIFICATION_SMTP_PASSWORD`) are set by env; the FCM service-account key is a file referenced by `NOTIFICATION_FCM_CREDENTIALSFILE` (never committed, never logged).
The two JWT secrets must differ and be ≥ 32 bytes; the `dev-` template values are refused when
`server.rest.env=production`.

### Migrations

`db/migrations/postgres/000001…000055_<verb>_<table>` — one table per pair, singular snake_case
names, `id VARCHAR(36) PRIMARY KEY` (UUIDs minted in Go), no FK / UNIQUE / NOT NULL / CHECK /
DEFAULT / index / trigger, `TIMESTAMPTZ` bookkeeping and `deleted_at` soft delete. Every rule those
constraints would enforce lives in the services (validated, unit-tested).

```bash
make migrate-create name=add_x   # needs the golang-migrate CLI
make migrate-up [step=N] [schema=x]
make migrate-down step=1
make migrate-version / make migrate-force version=N
```

**Owner action required — rollback files.** Per the database standard (§4.5) the tooling that wrote
this code may not write drop statements, so each `*.down.sql` is a placeholder (`SELECT 1;`). Before
relying on `migrate-down`, the project owner should replace the body of each file with the drop of
the table its `up.sql` creates, e.g. for `000016_create_roster_assignment.down.sql`:
`DROP TABLE IF EXISTS roster_assignment;` (likewise for the other tables).

## API

Base path `/api/v1`. Every response (success and error) is the envelope
`{code, message, errors[], data?, timestamp}`; lists are `data: {items, pagination}`. Exceptions:
`DELETE` → `204` empty body; file downloads (CSV exports, photos, documents) stream the file.
Request IDs come back in `X-Request-ID`.

Authentication: `Authorization: Bearer <access token>`. Merchant tokens (tenant users) and platform
tokens (SaaS staff) use different signing keys and audiences; neither is accepted by the other portal.

### 3.1 Multi-tenancy & Platform

| FR | Endpoint | Who |
|---|---|---|
| 1.1 | `POST /tenants/signup` — company + code + first admin; tenant starts on trial | public, rate-limited per IP |
| 1.1 | `GET /company`, `PUT /company` — company profile | any tenant role / tenant_admin |
| 1.4 | `POST /auth/login` `{companyCode,email,password,deviceId?}` | public, rate-limited per IP and per code+email |
| 1.4 | `POST /auth/refresh`, `POST /auth/logout` — rotating refresh tokens | public |
| 1.4 | `POST /auth/invitations/accept` `{token,password}` — activates the account and signs in | public |
| 1.4 | `POST /auth/password/forgot` (always 200), `POST /auth/password/reset` | public |
| 1.4 | `GET /auth/me`, `POST /auth/password/change` | any tenant role |
| 1.5 | `GET /users`, `POST /users/invitations`, `GET /users/:id`, `PATCH /users/:id/role`, `POST /users/:id/disable`, `POST /users/:id/enable` | tenant_admin |
| 1.5 / 3.6 | `POST /users/:id/reset-device` | tenant_admin, hr |
| 1.6 | `GET /settings`, `PUT /settings` — timezone, locale, working week, attendance & roster policy | any role / tenant_admin |
| 2.8 | `GET /audit-logs` | tenant_admin, hr |
| 3.8 | `POST /platform/auth/login` `{email,password}` — password step only; see "Platform security" below | SaaS staff |
| 3.8 | `POST /platform/auth/2fa/setup` `{challengeToken}`, `POST /platform/auth/2fa/enable` `{challengeToken,code}`, `POST /platform/auth/2fa/verify` `{challengeToken,code \| recoveryCode}` | challenge holder |
| 3.8 | `POST /platform/auth/refresh`, `/logout`, `GET /platform/auth/me`; `POST /platform/users/:id/reset-two-factor` | SaaS staff; super_admin |
| 1.7 / 3.8 | `GET /platform/tenants` (with employee counts only), `POST /platform/tenants`, `GET /platform/tenants/:id` | all staff / super_admin |
| 3.8 lifecycle | `POST /platform/tenants/:id/status` `{status: active\|suspended\|terminated, reason}` | super_admin |
| 1.7 | `PUT /platform/tenants/:id/plan` `{planId, maxEmployees?}` | super_admin, finance |
| 1.7 | `GET/POST /platform/plans`, `GET/PUT/DELETE /platform/plans/:id` | all staff / super_admin, finance / super_admin |
| 3.8 | `GET/POST /platform/users`, `PATCH /platform/users/:id`, `GET /platform/audit-logs` | super_admin |

### 3.2 Employee Information

| FR | Endpoint | Who |
|---|---|---|
| 2.1/2.2 | `GET /employees` (`?search&departmentId&positionId&workLocationId&managerId&status&employmentType&view=detail`), `POST /employees`, `GET /employees/:id[?view=detail]`, `PUT /employees/:id`, `DELETE /employees/:id` (soft) | read: admin, hr, manager (direct reports); write: admin, hr |
| 2.3 | `POST /employees/import` (multipart `file`, CSV), `GET /employees/export` (CSV) | admin, hr |
| 2.4 | `GET/POST /departments`, `GET/PUT/DELETE /departments/:id`; same for `/positions` and `/work-locations` (`latitude, longitude, radiusMeters`) | read: admin, hr, manager; write: admin, hr |
| 2.5 | `GET /me/profile`, `PATCH /me/profile` `{phone,address}`, `PUT /me/photo` | any role linked to an employee |
| 2.5 | `GET /employees/:id/photo`, `PUT /employees/:id/photo` | self/manager/HR, HR |
| 2.6 | `POST /employees/:id/invite` `{role?}`, `POST /employees/:id/deactivate` `{terminate?, terminationDate?}` | admin, hr |
| 2.7 | `GET/POST /employees/:id/documents`, `GET/DELETE /employees/:id/documents/:docId` | admin, hr |
| 2.8 | every employee change is diffed into `audit_log` (`GET /audit-logs?entityType=employee&entityId=`) | admin, hr |

CSV columns (import = export): `employeeNumber, fullName, email, phone, gender, birthDate, address,
emergencyContactName, emergencyContactPhone, emergencyContactRelation, departmentCode, positionCode,
managerEmployeeNumber, workLocationCodes (";"-separated, first = primary), joinDate, employmentType,
status, terminationDate`. Required: `employeeNumber, fullName, joinDate, employmentType`.

### 3.3 Attendance

| FR | Endpoint | Who |
|---|---|---|
| 3.1–3.6, 3.10 | `POST /attendance/clock-in`, `POST /attendance/clock-out` `{latitude, longitude, accuracyMeters, deviceId, isMockLocation, reason?, offline?, clientTime?}` | any role linked to an active employee |
| 3.4/3.5 | `GET /attendance-events?status=pending` (approval inbox), `GET /attendance-events/:id`, `POST /attendance-events/:id/photo` (multipart `file`; JPEG/PNG/WebP sniffed from the bytes, at most `storage.maxUploadBytes`, only by the employee who clocked, once, within 24 h) and `GET /attendance-events/:id/photo` (same visibility as the event), `POST /attendance-events/:id/approve` `{note?}`, `POST /attendance-events/:id/reject` `{note}` | admin, hr, manager (team) |
| 3.7/3.9 | `GET /attendance-days?date=` \| `?startDate&endDate` \| `?view=monthly&month=YYYY-MM` (`&employeeId&departmentId&status`) | admin, hr, manager |
| 3.9 | `GET /attendance-days/export` (same query, CSV, tenant-local times) | admin, hr, manager |
| 3.8 | `POST /attendance-corrections`, `GET /attendance-corrections`, `POST /attendance-corrections/:id/approve`, `/reject`, `/cancel` | employee / approvers / owner |
| 3.9 | `GET /me/attendance-events`, `GET /me/attendance-days?startDate&endDate`, `GET /me/attendance-corrections` | own data |

Events carry the raw coordinates, the server-computed distance, `inRange`, flags and the geofence
(`workLocation` with center and radius) for the map view.

### 3.4 Roster

| FR | Endpoint | Who |
|---|---|---|
| 4.1 | `GET/POST /shifts`, `GET/PUT/DELETE /shifts/:id` (`startTime, endTime` HH:MM; `end <= start` = cross-midnight; `breakMinutes`, `color`) | read: admin, hr, manager; write: admin, hr |
| 4.2 | `GET /roster-assignments?startDate&endDate[&employeeId&departmentId&status]`, `POST /roster-assignments`, `POST /roster-assignments/bulk`, `POST /roster-assignments/copy-week`, `DELETE /roster-assignments/:id` | admin, hr |
| 4.2 | `GET/POST /roster-templates`, `GET/PUT/DELETE /roster-templates/:id`, `POST /roster-templates/:id/apply` | admin, hr |
| 4.3 | assignment `type: day_off \| holiday`; `GET/POST /holidays`, `PUT/DELETE /holidays/:id` | read: any role; write: admin, hr |
| 4.4 | `POST /roster-assignments/publish` `{startDate,endDate,employeeIds?}` (notifies employees) | admin, hr |
| 4.5 | `GET /me/roster?startDate&endDate` (published), `GET /team/roster` (manager: direct reports, published; HR: all) | |
| 4.6 | every write returns `warnings[]`: `overlap, min_rest, max_daily_hours, max_weekly_hours, holiday_conflict, inactive_shift, leave_conflict` | |

### 3.5 Leave

All dates are tenant-local `yyyy-MM-dd`; quotas and balances are in days (steps of 0.5).

| FR | Endpoint | Who |
|---|---|---|
| 5.1 | `GET /leave-types` (`?search&activeOnly`), `GET /leave-types/:id` | any tenant role |
| 5.1 | `POST /leave-types`, `PUT /leave-types/:id` `{code,name,description?,isPaid,defaultAnnualQuota,requiresAttachment,allowHalfDay,isActive?}`, `DELETE /leave-types/:id` (soft, 409 once balances or requests exist) | admin, hr |
| 5.2 | `GET /me/leave-balances?year=` — `{entitlement, used, pending, remaining}` per type | own |
| 5.2 / 5.7 | `GET /leave-balances` (`?year&departmentId&employeeId&leaveTypeId`) — the balance report; `GET /leave-balances/export` (same filters, `?format=csv\|xlsx`) | admin, hr; manager (direct reports) |
| 5.2 | `POST /leave-balances/allocate` `{employeeId,leaveTypeId,year,mode:set\|adjust,days,note}` — manual set / adjust, note mandatory, audited | admin, hr |
| 5.2 | `POST /leave-balances/allocate-year` `{year,leaveTypeId?,departmentId?,proRate?,carryOver?,carryOverMax?}` — grants the types' default quota to active employees without a balance for the year (never overwrites); `proRate` gives people who joined that year the whole months from their join month (rounded down to half a day) and nobody who joins later; `carryOver` adds the previous year's remaining days up to `carryOverMax` (required, above 0) | admin, hr |
| 5.3 | `POST /leave-requests` — JSON `{leaveTypeId,startDate,endDate,startHalfDay?,endHalfDay?,reason}`, or `multipart/form-data` with the same fields plus an optional `file` (PDF/JPEG/PNG). HR and tenant admin may add `employeeId` to file for someone else, and `approve: true` to approve it in the same call (never their own request); the audit entry records who filed it | employee (own); admin, hr (on behalf) |
| 5.3 | `GET /me/leave-requests` (`?status&startDate&endDate`), `GET /leave-requests/:id` (with the per-day `breakdown`), `GET /leave-requests/:id/attachment` | owner; direct manager, hr, admin |
| 5.4 | `GET /leave-requests` (`?status&employeeId&departmentId&leaveTypeId&startDate&endDate`) | admin, hr; manager (direct reports) |
| 5.4 / 3.7 | `GET /leave-requests/inbox` — pending requests the caller can decide, oldest first (the leave part of the approval inbox) | admin, hr, manager |
| 5.4 | `POST /leave-requests/:id/approve` `{note?}`, `POST /leave-requests/:id/reject` `{note}` | approver (see decision 31) |
| 5.5 | `POST /leave-requests/:id/cancel` `{note?}` | owner while pending; admin, hr: pending, or approved and not started yet (note required) |
| 5.6 | no endpoint: `roster-assignments` writes return `leave_conflict` warnings and `attendance-days` report `on_leave` for approved leave | |
| 5.7 | `GET /leave-calendar?startDate&endDate[&employeeId&departmentId&leaveTypeId&status]` — per date who is on pending/approved leave (max 93 days) | employee: own; manager: team + self; admin, hr: all |

### 3.6 Overtime

Dates are tenant-local `yyyy-MM-dd`, times `HH:MM`; instants (`startAt`, `endAt`) are UTC. Durations are in
minutes.

| FR | Endpoint | Who |
|---|---|---|
| 6.3 | `GET /overtime-rules` — `{minDurationMinutes, maxHoursPerDay, maxHoursPerMonth, roundingMinutes (0\|15\|30\|60), roundingMode (down\|nearest), isDefault}` | any tenant role |
| 6.3 | `PUT /overtime-rules` (full body, same fields) | admin, hr |
| 6.1 | `POST /overtime-requests` `{source?: request\|claim, workDate, startTime, endTime \| durationMinutes, reason}` (`endTime` at or before `startTime` = next day) | employee (own) |
| 6.1 | `GET /me/overtime-requests` (`?status&source&startDate&endDate`) | own |
| 6.2 | `GET /overtime-requests` (`?status&source&employeeId&departmentId&startDate&endDate`) | admin, hr; manager (direct reports) |
| 6.2 / 3.7 | `GET /overtime-requests/inbox` — pending requests the caller can decide, oldest first (the overtime part of the approval inbox) | admin, hr, manager |
| 6.2 | `GET /overtime-requests/:id` | owner; direct manager, hr, admin |
| 6.2 | `POST /overtime-requests/:id/approve` `{note?}`, `POST /overtime-requests/:id/reject` `{note}` | approver (see decision 41) |
| 6.2 | `POST /overtime-requests/:id/cancel` `{note?}` | owner while pending; admin, hr: pending, or approved in a month that is not closed (note required) |
| 6.4 | `GET /me/overtime-summary?month=yyyy-MM` (default: current month) | own |
| 6.4 | `GET /overtime-summary?month=yyyy-MM[&departmentId&employeeId]`, `GET /overtime-summary/export` (same filters, CSV) | admin, hr; manager (direct reports) |

A request carries `employeeNumber`, `employeeName`, `source`, `workDate`, `startTime`, `endTime`,
`crossesMidnight`, `minutes` (computed), `paidMinutes` (rounded), `verifiedMinutes` (claims), `status`,
`reviewNote`, and the caller's `canDecide` / `canCancel` flags. Summary rows: `requestCount`,
`computedMinutes`, `paidMinutes` (the payroll input), `paidHours`.

### Payroll (PRD stages 1-4: pay setup, pay run, payslip delivery and bank file, statutory deductions)

Everything under `/api/v1/payroll` is for **tenant_admin and hr only** (managers and employees get 403; the
service checks the role again). Amounts are whole rupiah (`int64`), dates `yyyy-MM-dd`, periods `yyyy-MM`.
Every read or change of a salary, pay item, payslip, run state or export is written to the audit trail
(entity types `employee_salary`, `employee_pay_item`, `pay_component`, `payroll_setting`, `payroll_run`,
`payslip`, `employee_bank_account`, and for stage 4 `statutory_setting`, `statutory_rate`, `statutory_bracket`, `statutory_ptkp`,
`statutory_ter_rate`, `statutory_confirmation`, `employee_tax_profile`); a failed audit write refuses the request (changes roll back). Salary data is in its own tables
and never appears in the employee list, detail or export.

| Endpoint | Body / query | Who |
|---|---|---|
| `GET` / `PUT /payroll/settings` | `{payDay 1-31, workingDayBasis roster\|fixed, fixedWorkingDays, overtimeDivisor, overtimeFirstHourPercent, overtimeNextHourPercent, deductUnpaidLeave, deductAbsent}` (+ `isDefault` on read) | admin, hr |
| `GET /payroll/components` | `?page&pageSize&search&kind&active` | admin, hr |
| `POST /payroll/components` (201), `PUT /payroll/components/{id}`, `GET`, `DELETE` (204, soft) | `{code, name, kind earning\|deduction, calc fixed\|percent_of_base, defaultAmount, defaultPercent, taxable, active}` | admin, hr |
| `GET /payroll/employees/{employeeId}/salary` | `?asOf` → `{employeeId, employeeNumber, employeeName, asOf, current, history[]}` | admin, hr |
| `PUT /payroll/employees/{employeeId}/salary` | `{baseSalary, effectiveFrom, note}` (new date = new history row; same date = correction) | admin, hr |
| `GET` / `POST /payroll/employees/{employeeId}/pay-items`, `PUT` / `DELETE .../pay-items/{id}` | `{componentId, amount?, percent?, effectiveFrom, effectiveTo?}` | admin, hr |
| `POST /payroll/runs` (201) | `{period}` | admin, hr |
| `GET /payroll/runs` | `?page&pageSize&status&year` | admin, hr |
| `GET /payroll/runs/{id}` | summary incl. totals and `warnings[]` | admin, hr |
| `POST /payroll/runs/{id}/calculate` | draft or calculated (recalculate) | admin, hr |
| `POST /payroll/runs/{id}/approve`, `/lock` | calculated -> approved -> locked | **admin only** |
| `POST /payroll/runs/{id}/void` | `{reason}`; draft/calculated (hr, admin), approved (admin); locked cannot be voided | admin, hr |
| `GET /payroll/runs/{id}/payslips` | `?page&pageSize&search` | admin, hr |
| `GET /payroll/runs/{id}/payslips/{payslipId}` | payslip with `lines[]` | admin, hr |
| `GET /payroll/runs/{id}/export` | `?format=csv\|xlsx` (formula-safe, max 50,000 rows) | admin, hr |
| `GET /payroll/runs/{id}/payslips/{payslipId}/pdf` | `application/pdf` (any run status) | admin, hr |
| `GET` / `PUT /payroll/employees/{employeeId}/bank-account` | `{bankName, bankCode?, accountNumber, accountHolder}` -> `{employeeId, employeeNumber, employeeName, configured, bankName, bankCode, accountNumber, accountNumberMasked, accountHolder, updatedAt}` | admin, hr |
| `GET /payroll/runs/{id}/bank-file` | `?format=csv` (approved or locked runs only, else 409) | **admin only** |
| `GET /payroll/runs/{id}/bank-file/summary` | `{runId, period, includedCount, total, missing:[{employeeId, employeeNumber, employeeName, reason}]}`, reason `no_bank_account` or `zero_net` | **admin only** |

Employee self-service (outside `/payroll`: any signed-in tenant user whose account is linked to an employee; the
employee always comes from the token, never from a path or query value, so only the caller's own payslips are
reachable; a platform token or an account without an employee gets 403):

| Endpoint | Output |
|---|---|
| `GET /me/payslips` `?page&pageSize&year` | `{items:[{id, period, gross, totalDeductions, net, runStatus}], pagination}` newest period first |
| `GET /me/payslips/{id}` | `{id, period, gross, totalDeductions, net, runStatus, companyName, employeeNumber, employeeName, baseSalary, basePay, overtimePay, employedDays, periodDays, workingDayBasis, overtimeMinutes, unpaidLeaveDays, absentDays, lines:[{code, name, kind, source, amount, taxable}]}` |
| `GET /me/payslips/{id}/pdf` | `application/pdf`, `Content-Disposition: attachment` |

Only payslips of runs with status `approved` or `locked` are visible (never draft, calculated or voided). A payslip
that belongs to someone else, to another tenant, to a run that is not visible, or that does not exist is the same
`404` (never `403`). Every list, read and PDF download is audited (`payslip` actions `self_list`, `self_read`,
`self_pdf`); a failed audit write refuses the request. Responses carry `Cache-Control: no-store`.

**Payslip PDF** (`internal/module/payroll/pdf.go`): rendered server-side from the immutable payslip snapshot with
`github.com/go-pdf/fpdf` (pure Go, MIT, the maintained fork of gofpdf; no CGO, works with `CGO_ENABLED=0`). A4 layout:
company name, period, employee number and name, department and position (best effort), earnings and deductions
tables, gross / deductions / net, working facts (days employed, working-day basis, overtime, unpaid leave, absent
days) and the footer "Generated by siHR - <time in the company time zone>" with page numbers. Amounts use the
Indonesian format (`Rp 1.234.567`). It uses the built-in Helvetica font, so characters outside Latin-1 / cp1252
print as `?` (embedding a TTF font is a follow-up). Long names are shortened to their cell and any number of lines
paginates. HR / admin downloads go through `/payroll/runs/{id}/payslips/{payslipId}/pdf` (audit action `pdf`).

**Bank account** (`employee_bank_account`): one live row per employee; a `PUT` retires the old row (soft delete, kept
as history) and inserts the new one. Account number: digits only, 5 to 20 (spaces and hyphens are stripped);
holder name and bank name required. Only tenant admin and HR can read or write it; the full number is returned only
there. The audit trail and logs hold the masked number (`******7890`), never the full one. The number is stored in
plain text in the database (column encryption / a KMS is a follow-up); do not copy it into support tickets.

**Bank transfer file** (generic CSV, UTF-8 with BOM, formula-safe through `internal/export`): columns
`employeeNumber, accountHolder, bankName, bankCode, accountNumber, amount, description`; `amount` is the net in whole
rupiah, `description` is `Gaji <yyyy-MM>`. Employees without a bank account, and employees with a net of 0, are not in
the file; `/bank-file/summary` lists them with the reason. Spreadsheet programs may show long account numbers in
scientific notation or drop leading zeros: import the column as text. Bank-specific formats (BCA, Mandiri
KlikBisnis, ...) are not built (follow-up). Generating the file or the summary is audited (`bank_file`,
`bank_file_summary`, with counts and total only).

**Payslip notification**: when a run is approved every employee with a payslip gets one notification of type
`payslip.available` (title `Payslip <yyyy-MM> is available`, body without amounts, `data = {id: <payslip id>,
employeeId}`; deep link: open `GET /me/payslips/{id}`) through the notification dispatcher, so push (FCM) and email
(SMTP; `payslip.available` is on the email allow-list) follow the existing configuration. It is sent after the
approval is committed, in the request, with a 25 s budget; a failure is logged and never fails the approval. Very
large companies should move this to a queue (follow-up).

Calculation (`internal/module/payroll/calc.go`, pure functions): base pay = base salary x employed days / calendar
days of the month (joiners and leavers); percent components are a percent of that base pay, fixed components are
not pro-rated; overtime = approved paid minutes per work date at `base / overtimeDivisor` per hour, the first hour
of a day at `overtimeFirstHourPercent`, the rest at `overtimeNextHourPercent`; unpaid leave days (approved leave of
types with `isPaid=false`) and absent days (attendance computation, inside the employed days) each cost
`base / working-day basis` per day (full, not pro-rated, salary); the basis is the roster's scheduled days of the
month (fallback `fixedWorkingDays`, 22 by default) or always `fixedWorkingDays`. Every line is rounded to whole
rupiah, gross = earning lines, deductions = deduction lines, `net = max(0, gross - deductions)` (`floored` and the
`net_floored` warning when raised to 0). Employees with no salary in force are `warnings[]` of the run, not failures.
Employees that are inactive, joined after the month or left before it are skipped. `StatutoryCalculator`
(default `NoopStatutory`) is the hook for BPJS / PPh 21 (stage 4, below): its lines are added to the payslip before the totals.
Payslips and lines are snapshots: a recalculation (draft/calculated only) soft-deletes and rewrites them; approved
and locked runs are never touched.

### Payroll stage 4: statutory deductions (BPJS + PPh 21)

> **NOT TAX ADVICE. Verify everything against PMK 168/2023 (lampiran), PP 58/2023, UU HPP and the BPJS letters.**
> Every default below was taken from **third-party summaries**, not from the official texts. They are flagged
> `needsVerification: true` in the API until a **tenant admin** confirms them, and a run cannot be approved while
> statutory calculation is on and the rules are unconfirmed. The owner or an accountant must check each figure
> before the first real payroll. The software developer and this README are not tax or legal advisors.

**Principle: rates are data.** No tax or BPJS figure is in the calculation code (`statutory_calc.go` is pure functions
over values passed in). Everything lives in per-tenant tables, effective dated (`effective_from`, always the first of a
month; the version with the latest date not after the pay month is used), seeded with defaults on the first read of
`GET /payroll/statutory/settings`, changed by tenant admins only and audited. Every payslip stores a JSON snapshot of the
rule versions and parameters it was calculated with (`statutorySnapshot`).

Statutory calculation is **off by default** per tenant (`statutoryEnabled=false`): runs are then exactly the stage 1-3 runs
(same lines, totals, export columns). The hook is `StatutoryCalculator` (`statutory.go`); `RuleStatutory` implements it and the
optional `StatutoryRunStarter`, so a run loads the rules, tax profiles and year-to-date figures once. The run logic only
appends the returned lines.

**Tables** (migrations 000040-000048): `statutory_setting`, `statutory_rate`, `statutory_bracket`, `statutory_ptkp`,
`statutory_ter_rate`, `statutory_confirmation`, `employee_tax_profile`; new columns on `payroll_run` (`employer_cost_total`,
`statutory_applied`) and `payslip` (`employer_cost_total`, `taxable_income`, `pension_contribution`, `pph21`, `statutory_snapshot`).
All `down.sql` files are placeholders, like the earlier ones.

**Endpoints** (all under `/api/v1/payroll`; read = tenant admin and HR, write = tenant admin only; managers and employees 403):

| Endpoint | Body / query | Who |
|---|---|---|
| `GET` / `PUT /statutory/settings` | `{statutoryEnabled, jkkRatePercent, includeEmployerBpjsAsTaxable, nonNpwpSurchargeEnabled, nonNpwpSurchargePercent?, biayaJabatanPercent?, biayaJabatanMonthlyCap?, umkFloor?}` -> same + `jkkRiskClasses, needsVerification, confirmedBy, confirmedAt, rulesNeedVerification, disclaimer` | read admin+hr, write admin |
| `GET /statutory/rates` | `{items:[{id, program kes\|jht\|jp\|jkm, effectiveFrom, employeePercent, employerPercent, wageCap (0 = none), note, needsVerification, confirmedBy, confirmedAt, inForce}], disclaimer}` | admin, hr |
| `PUT /statutory/rates` | `{program, effectiveFrom yyyy-MM-01, employeePercent, employerPercent, wageCap, note}`: same (program, date) is corrected, a new date adds a version | admin |
| `GET` / `PUT /statutory/brackets` | `{effectiveFrom, brackets:[{lowerBound, upperBound (null on the last), ratePercent}]}` (whole version) -> `{items:[{effectiveFrom, needsVerification, confirmedBy, confirmedAt, inForce, brackets[]}]}` | read admin+hr, write admin |
| `GET` / `PUT /statutory/ptkp` | `{effectiveFrom, values:[{status, annualAmount}]}` (all eight statuses) -> items with `values:[{status, terCategory, annualAmount}]` | read admin+hr, write admin |
| `GET /statutory/ter` | `?category=A\|B\|C` -> `{items:[{category, effectiveFrom, needsVerification, confirmedBy, confirmedAt, inForce, brackets:[{lowerBound, upperBound, ratePercent}]}], missingCategories[], disclaimer}` | admin, hr |
| `POST /statutory/ter/import` | `?dryRun=true\|false` (**default true**). Multipart: form field `file` (CSV, max 1 MiB) + `effectiveFrom`; or JSON `{effectiveFrom, csv}` or `{effectiveFrom, rows:[{category, lowerBound, upperBound, ratePercent}]}` -> `{dryRun, valid, imported, effectiveFrom, rowCount, categories:[{category, rowCount, firstRatePercent, lastRatePercent, lastLowerBound, replaces}], errors:[{line, field, message}]}` | admin |
| `POST /statutory/confirm` | `{note?}` (body optional) -> `{confirmedBy, confirmedAt, ruleCount, ruleVersions:[{type, key, effectiveFrom}]}` | admin |
| `GET` / `PUT /employees/{employeeId}/tax-profile` | `{ptkpStatus, taxNumber?, taxEnabled, bpjsKesehatan, bpjsJht, bpjsJp}` -> `{employeeId, employeeNumber, employeeName, configured, ptkpStatus, terCategory, taxNumber, taxNumberMasked, hasTaxNumber, taxEnabled, bpjsKesehatan, bpjsJht, bpjsJp, updatedAt}` | read admin+hr (HR gets `taxNumber` empty, only the masked form), write admin |
| `GET /runs/{id}/statutory-report` | CSV: `period, employeeNumber, employeeName, taxableIncome, bpjsKesehatanEmployee/Employer, bpjsJhtEmployee/Employer, bpjsJpEmployee/Employer, bpjsJkkEmployer, bpjsJkmEmployer, pph21, employeeBpjsTotal, employerCostTotal` + a Total row. A filing-preparation aid, **not** an official e-filing format | admin, hr |

Run and payslip outputs gain: run `employerCostTotal`, `statutoryApplied`; payslip summary `employerCostTotal`; payslip detail
`employerCosts[]` (same shape as `lines[]`, kind `employer_cost`) and `statutorySnapshot` (JSON or null); the export gets the columns
`employeeBpjs, pph21, employerCost` (only for runs calculated with statutory on). `lines[]` of the payslip and of `/me/payslips`
never contain employer costs. Run `warnings[]` (`{employeeId, employeeNumber, employeeName, code, message}`) gain the codes below.

**Payslip lines** (source `statutory`): employee share, kind `deduction`: `BPJS_KES_EMP`, `BPJS_JHT_EMP`, `BPJS_JP_EMP`, `PPH21`.
Employer share, kind `employer_cost` (stored on the payslip and totalled on the run; **not** part of gross, deductions or net):
`BPJS_KES_ER`, `BPJS_JHT_ER`, `BPJS_JP_ER`, `BPJS_JKK_ER`, `BPJS_JKM_ER`. Zero amounts produce no line.

**Warnings**: `tax_table_missing`, `rules_unconfirmed`, `rates_missing` are **blocking** (approve answers 409 with the reason; fix, then
recalculate); `tax_overpaid`, `tax_profile_missing`, `ytd_incomplete` are informational. `rules_unconfirmed` and `rates_missing` are run-level
(empty `employeeId`).

**Approval gate** (`POST /runs/{id}/approve`): 409 when statutory calculation is on and (a) the run was calculated before it was switched on,
(b) the run carries a blocking warning. Confirming after a calculation does not unblock the old run: recalculate it.

**BPJS calculation** (per employee, on the full monthly base salary, not pro-rated; `CalcBPJS`): rate x wage, wage limited to the program's
`wageCap` when it is not 0; Kesehatan wage first raised to `umkFloor` when one is set; JHT, JKK, JKM have no cap (cap 0 in their rows);
each amount rounded half up to whole rupiah. An employee only pays and costs a program they are enrolled in (profile flags `bpjsKesehatan`,
`bpjsJht`, `bpjsJp`); JKK and JKM, which have no flag, apply when the employee is enrolled in JHT **or** JP. JKK uses the setting
`jkkRatePercent` (must be one of 0.24, 0.54, 0.89, 1.27, 1.74); JKM, JHT, JP, Kesehatan come from the rates table.

**PPh 21** (only when the profile has `taxEnabled`):
- *Taxable income of the month* = base pay + overtime + earnings flagged `taxable` (the hook's `TaxableGross`), plus, when
  `includeEmployerBpjsAsTaxable` (default true), the employer Kesehatan, JKK and JKM amounts. Unpaid-leave / absent deductions do not reduce it (simplification).
- *January to November* (TER): rate looked up in the imported TER table of the employee's category (A = TK/0, TK/1, K/0; B = TK/2, TK/3, K/1, K/2;
  C = K/3) by taxable income; tax = taxable income x rate. No surcharge in this method. Without a table for the category: `tax_table_missing`, no
  `PPH21` line.
- *December and the leaving month* (the month of the employee's termination date): annual calculation.
  year taxable = year-to-date taxable (payslips of **approved or locked** runs of the same year before this period) + this month;
  biaya jabatan = min(`biayaJabatanPercent` of it, `biayaJabatanMonthlyCap` x months worked), months worked = earlier payslips + 1 (so a joiner is pro-rated);
  less the employee JHT + JP of the year; less the annual PTKP of the status (not pro-rated); the result (PKP) is rounded **down to whole thousands**;
  tax by the progressive brackets (marginal), x (1 + `nonNpwpSurchargePercent`) when `nonNpwpSurchargeEnabled` and the profile has no tax number
  (NPWP/NIK); minus the PPh 21 already withheld in the system. The result is the withholding of the month; negative -> 0 and `tax_overpaid`
  (refunds are out of scope). `ytd_incomplete` warns when an earlier month of the year is missing or was calculated with statutory off.
- Amounts are rounded half up per line. Unit tests (`statutory_calc_test.go`) show the arithmetic of every case.

**Confirmation workflow**: (1) read `GET /statutory/settings`, `rates`, `brackets`, `ptkp`; (2) import the **official** TER table
(`ter/import`, preview with `dryRun=true` first); (3) correct anything that differs from the official sources (`PUT`); (4) `POST /statutory/confirm`
(records who, when and which versions in `statutory_confirmation` and the audit trail); (5) `PUT /statutory/settings` with `statutoryEnabled=true`;
(6) create tax profiles; (7) calculate. Any later change to a rule row (or a parameter other than the on/off switch) makes it `needsVerification`
again.

**TER import rules** (CSV header `category,lowerBound,upperBound,ratePercent`; UTF-8, BOM allowed, max 1 MiB / 3,000 rows): category A, B or C;
per category the first bracket starts at 0, brackets ascend in file order with no gap or overlap (bounds are inclusive whole rupiah, so each
`lowerBound` = previous `upperBound` + 1), only the last bracket is open ended (empty `upperBound`) and it must be, rate 0 to 100 with at most four decimals.
Rows replace the table of the same category and `effectiveFrom`; categories not in the file are untouched. Invalid: dry run answers 200 `valid:false` with
`errors[]`, a real import answers 422 and stores nothing. **No TER bracket is seeded** (third-party tables disagree; the official one is the lampiran of
PMK 168/2023).
`db/seed/ter_table_SAMPLE_UNVERIFIED.csv` is a *fictional* table in the right shape for tests and dev only (a CSV cannot carry a comment, so the
warning lives here and in the file name); `db/seed/seed_dev.sql` loads the same figures for tenant ACME in **dev only**. Never import it into a real tenant.

**Defaults seeded** (all unverified; from third-party summaries): BPJS Kesehatan employee 1% / employer 4%, wage cap Rp 12,000,000; JHT 2% / 3.7%, no cap;
JP 1% / 2%, cap Rp 10,547,400 until Feb 2026 and Rp 11,086,300 from 2026-03-01 (adjusted each March: add a new row with the new date); JKK employer 0.24%
(risk class I); JKM employer 0.3%; no UMK floor. PTKP per year: TK/0 54,000,000; TK/1 and K/0 58,500,000; TK/2 and K/1 63,000,000; TK/3 and K/2 67,500,000;
K/3 72,000,000. Brackets: 0-60M 5%, 60-250M 15%, 250-500M 25%, 500M-5B 30%, above 5B 35%. Non-NPWP surcharge on, 20%. Biaya jabatan 5%, max Rp 500,000 per month.
The brackets and PTKP start 2024-01-01, the BPJS rates 2026-01-01 (a pay month before a rule's first date has no rule: `rates_missing` / `tax_table_missing`).

**Out of scope / limitations**: THR, bonus and other irregular one-off income (taxed on their own rules); refunds of overpaid tax; PTKP/dependants changes
mid-year; foreign employees, severance and pension payouts; BPJS salary base other than the base salary (fixed allowances are not included in the wage);
BPJS contribution caps below the minimum wage; the e-filing formats (e-Bupot, BPJS upload files); tax paid by the employer (gross-up); the year-to-date uses
only approved/locked runs of this system (no opening balances for payroll run elsewhere before go-live: use a run per earlier month or accept `ytd_incomplete`).
Only a program-level rate/cap is dated: the settings row (JKK class, surcharge, biaya jabatan, UMK floor) is edited in place, audited with before and after,
and the values used are in each payslip's snapshot.

**Go-live checklist**
1. Have an accountant check every default (settings, rates, brackets, PTKP) against PMK 168/2023, UU HPP and the current BPJS letters; correct them with `PUT`.
2. Import the official TER table (A, B, C) with `dryRun=true`, review the preview, import for real.
3. Confirm with `POST /statutory/confirm`.
4. Create a tax profile for every employee (PTKP status, NPWP/NIK, BPJS flags); no profile = no statutory line (`tax_profile_missing`).
5. Run a parallel month: compare the system's BPJS and PPh 21 per employee with the payroll you did before.
6. If you start mid-year, remember the December calculation needs every earlier month of the year as an approved/locked run with statutory on.
7. Switch `statutoryEnabled` on at the start of a tax year if possible (otherwise December is understated/overstated: `ytd_incomplete`).
8. Update the JP cap every March and re-confirm.
9. Keep the audit trail: every rule change, import, confirmation and tax profile access is recorded (the tax number appears masked only).

## Design decisions (open PRD questions and defaults)

**Tenancy and auth**
1. **Tenant isolation is enforced in the data layer, not with row-level security** (the database
   standard forbids DB logic). Every tenant-owned query goes through `database.Tenant(ctx, …)`, which
   adds `tenant_id = <token tenant> AND deleted_at IS NULL` and **fails closed** (`ErrNoTenant`, no SQL
   issued) when no tenant is bound. Inserts overwrite `tenant_id` from the context. The tenant is bound
   only by the auth middleware (from the verified token) or server-side after resolving a company code
   / one-time token — never from client parameters. `internal/module/isolation_test.go` drives the real
   repositories in GORM dry-run mode and asserts every statement is restricted to the caller's tenant.
2. **Company code**: 4–12 ASCII letters/digits, stored upper-case, case-insensitive; never recycled
   (uniqueness is checked against soft-deleted tenants too); reserved words configurable. Sign-up must
   say when a code is taken ("company code is not available", same message for reserved) — that is
   rate-limited per IP. **Login never reveals** whether a code exists: unknown code, unknown email,
   wrong password and inactive account give the identical 401, with a dummy bcrypt run for equal timing.
3. **Suspended / terminated tenants** are rejected with a clear 403 message, but only after the
   credentials were verified (so the status is not an enumeration oracle). An expired trial behaves as
   suspended until a super admin activates the tenant. Lifecycle: trial → active → suspended ⇄ active →
   terminated (final; data retained, no deletion code).
4. **Tokens**: HS256 JWT access tokens with `tenant_id`, `user_id`, `role` (+ `employee_id`) claims;
   merchant 15 min, platform 10 min. Refresh tokens are opaque random values stored as SHA-256 hashes,
   rotated on every use, with reuse detection (a replayed rotated token revokes all of that user's
   sessions). Merchant refresh 30 days (mobile), platform 12 h. Different secrets **and** audiences per
   portal.
5. **Session re-check** (`tenant.sessionCheck`, default on): each merchant request re-checks that the
   user is active, the role unchanged and the tenant accessible, so suspension, deactivation and role
   changes apply immediately (two PK lookups per request; turn off to rely on the 15-min token TTL).
6. **Rate limiting**: in-memory fixed windows — login 30/5 min per IP and 5/15 min per company code +
   email; sign-up and forgot-password 10/h per IP. Per process: put a shared limiter (Redis) behind the
   same interface when running several replicas.
7. **Password policy**: ≥ 8 chars with a letter and a digit, bcrypt. Invite links valid 7 days, reset
   links 1 h, both single-use; reset and password change revoke all sessions.
8. **RBAC (fixed roles)**: tenant_admin = everything incl. company profile, settings and user roles;
   hr = employees, master data, roster, attendance review, audit log (cannot grant tenant_admin/hr);
   manager = read master data, own direct reports (employees, team roster, attendance and corrections)
   and review them; employee = self-service only. The last active tenant_admin (and the last super
   admin) cannot be demoted or disabled.
9. **Platform portal**: separate `platform_user` table and login; staff never get a tenant in their
   token, so tenant-scoped APIs are unreachable; tenant listings show employee *counts* only. All
   platform actions (incl. failed logins) go to `platform_audit_log`. First super admin via
   `server platform create-user` (password on stdin).
10. **Plans**: manual assignment by super_admin/finance; the tenant's effective `max_employees` is copied
    from the plan (optional per-tenant override). The cap counts non-terminated employees and is checked
    inside the write transaction with the tenant row locked (create, import, re-activation).

**Employees**
11. Employee email is unique per tenant when set; employee number unique per tenant (case-insensitive).
    Reporting line: manager must exist, not be terminated, no self-reference or cycles. Manager scope =
    **direct reports only** (not recursive).
12. Termination (status `terminated` or `POST …/deactivate {terminate:true}`) disables the login and
    revokes sessions. `DELETE /employees/:id` is a soft delete (prefer termination).
13. CSV import is **all-or-nothing upsert by employeeNumber**, max 5 000 rows; all row errors are
    returned at once as `row N: field` validation details; managers may reference rows in the same file.
    Export neutralises spreadsheet formula injection. Every table export also accepts `?format=xlsx` (employees, attendance days, leave balances, overtime summary): the Excel file is built from the same CSV (`internal/xlsx`, `excelize`), so both always hold the same rows; numbers become numeric cells, identifiers with leading zeros stay text and nothing is written as a formula. **Excel import is skipped** (CSV only).
14. Self-service edits are limited to phone, address and photo; every change is diffed into the audit log.
15. Documents (FR-2.7) are stored through the `storage.Storage` interface with a local-disk driver
    (S3 is a drop-in). Deleting a document soft-deletes the metadata; files are never hard-deleted.

**Attendance**
16. **Server-authoritative**: distance is always recomputed with Haversine from raw coordinates against
    the employee's assigned, active work locations (multiple per employee supported); the client's
    opinion is ignored. Server time is the event time for online events.
17. In range → auto-approved. Out of range, **no assigned location**, low accuracy (default > 100 m) or
    offline → `pending` and a **reason is mandatory** (422 asks the app for it). Mock location default
    = **reject**; low-accuracy default = pending; both configurable (`pending|reject`). Device binding is
    **off by default**; when on, the first device seen is bound (login or clock) and others refused until
    HR resets it. Optional proof photo on clock events: column exists (`photo_key`), upload endpoint not
    built (post-MVP).
18. **Approver** (open question 3): configurable `approverMode`, default `manager_or_hr` (direct manager,
    HR or tenant admin); `hr_only` available. Nobody can review their own events. Notes are mandatory on
    reject. Rejected events never count and do not block re-submission.
19. **Offline (FR-3.10, decision)**: the app may sync queued events with `offline: true` and `clientTime`.
    The device time becomes the effective time for late/early computation, the server receive time is
    stored alongside (`serverReceivedAt`), and offline events **always require approval**. Accepted only
    if not more than 2 minutes in the future and not older than `tenant.offlineMaxAge` (72 h); older
    gaps go through a correction request.
20. **Work date**: a clock-in belongs to the published shift whose window `[start − clockInWindow (240
    min), end]` contains it (closest start wins), so night shifts keep their start date; otherwise the
    tenant-local calendar date. A clock-out attaches to the open clock-in of the last 24 h (no clock-in
    → 409, use a correction). One clock-in and one clock-out per work date (split shifts are post-MVP).
21. **Late / early / absent (FR-3.7)** use the **published** roster only: late when the approved clock-in
    is after `start + lateGrace` (default 10 min) and the minutes are counted from the shift start;
    early leave symmetric with `earlyLeaveGrace`; **absent** only when a published shift is over with no
    approved or pending clock-in and no leave; pending clock-in → `pending_approval`; no published roster
    → `no_schedule` (no absence computed); day off / holiday → `day_off` / `holiday`, work on those days
    is flagged `offDayWork` (overtime is 3.6). Worked minutes subtract the shift break.
22. Corrections (FR-3.8): one pending correction per employee/date/type; approval creates an approved
    `source=correction` event and supersedes a pending event of the same type.
23. Leave feeds both the roster leave-conflict warning and the attendance `on_leave` status through the
    `LeaveChecker` hook (see Leave below); the `roster.NoLeave` stub is gone.

**Roster**
24. One assignment (shift / day off / holiday) per employee per date; writes upsert. New assignments are
    **draft**; `publish` makes them visible to employees and to attendance and sends a notification.
    Editing or deleting a **published** assignment keeps it published and notifies the employee
    ("roster changed").
25. Validation warnings never block (FR-4.6). Defaults: max 12 h/day, 48 h/week, 8 h minimum rest; all
    in tenant settings. Leave conflicts via the hook above.
26. Templates are cycles of N days (weekly = 7, rotations like 4-on-4-off) applied from an anchor date;
    copy-week copies Mon–Sun. Ranges are limited to 62 days per request; roster reads return the whole
    range in one page (`pagination` reflects a single page).
27. **Time zones**: all instants are stored and returned in UTC (RFC 3339); dates/shift times are
    tenant-local using the tenant timezone. Per-location time zones are post-MVP.

**Other**
28. Notifications go through `notify.Notifier`; the MVP driver logs them (invite/reset links only when
    `notification.logLinks` is on, which is refused in production). FCM/APNs/email are post-MVP.
29. No hard deletes anywhere; deletes are soft (`deleted_at`). Uniqueness without DB constraints is
    checked in the service; concurrent writers are serialised with row locks where it matters (tenant
    row for the employee cap, employee row for roster writes and clock events).

**Leave**
30. **Balance-tracked types**: a type consumes a yearly balance only when it is paid *and* has a default
    quota > 0 (`tracksBalance`). Unpaid types and paid types without quota are unlimited. Unpaid types cannot
    carry a quota. A request records `uses_balance` at submit time, so changing a type later never
    corrupts reservations. A tracked type without an allocated balance for a year the request touches is
    refused (422, "ask HR to allocate"); there is no lazy auto-allocation. `remaining = entitlement - used -
    pending`. Entitlement can never be set below `used + pending`.
31. **Approval** follows attendance: `approverMode` `manager_or_hr` (default) lets the direct manager
    (`employee.manager_id`), HR and tenant admin decide; `hr_only` leaves it to HR and tenant admin (managers
    still read their team's requests and see an empty inbox). Nobody decides their own request, so an HR user's
    or manager's own request is decided by another HR user or the tenant admin. Single level only (the optional
    HR second level is not built). Reject needs a note; the employee is notified of every decision.
32. **Working-day rule** (`leave.CountDays`), per calendar date of the request in the tenant time zone:
    (1) a tenant public holiday never counts; (2) a *published* roster day off / holiday of that employee
    never counts; (3) a published roster shift counts even outside the working week (store staff working
    Saturdays); (4) otherwise `tenant_setting.working_days` decides. Draft roster days are ignored. A half
    day (`startHalfDay` / `endHalfDay`, only if the type allows) turns the first / last calendar date into 0.5
    and has no effect when that date is not a working day (it does not slide to the next one); a single-day
    half request uses `startHalfDay` alone. A range with no working day is refused. The roster is read at
    submit time and the counted days are stored (`leave_request_day`), so later roster edits do not change an
    existing request.
33. **Validation at submit**: employee must be linked and `active`; type active; end >= start, at most
    `leave.maxRangeDays` (366) long; start not earlier than today - `leave.backdateDays` (7, tenant time
    zone); an attachment (PDF/JPEG/PNG, `storage.maxUploadBytes`) when the type requires one. **Overlap** is
    per employee over counted days against pending and approved requests of any type: a day may hold at
    most 1.0 unit, so two half-day requests on one date are fine, a third is a 409.
34. **Balance transitions in one transaction** (employee row `FOR UPDATE`, balance rows `FOR UPDATE`,
    all years computed before any is written): submit reserves (`pending += n`, needs `remaining >= n`),
    approve commits (`pending -> used`), reject / cancel-pending releases, HR cancel of an approved request
    restores (`used -= n`). A request crossing New Year draws on both years' balances (units are split by
    calendar year of each day). Only HR / admin may cancel an approved request, only while it has not started
    (`startDate` after today), with a note, and not their own.
35. **Roster / attendance hook (FR-5.6)**: `leave.Checker` implements `OnLeave` for both modules by reading
    approved `leave_request_day` rows, so it has no dependency on their services (roster and attendance only
    declare the interface; `serve.go` builds the Checker first, then roster, attendance, leave). Roster writes
    return `leave_conflict` for a shift on an approved leave day (half days included); attendance reports
    `on_leave` instead of `absent` when there is no clocking (a day with an approved clock-in stays `present`).
    Pending leave affects neither.
36. **Attachments** are stored under `tenants/<tid>/employees/<eid>/leave/<requestId>.<ext>` through
    `storage.Storage` before the database transaction; a failed transaction can leave an orphan object (no
    delete by design). Readable by the owner, the direct manager, HR and tenant admin.
37. **Reports**: calendar rows come from `leave_request_day` joined to its request (status read from the
    request, no copy); the balance report lists existing balance rows only (unpaid / unlimited types have
    none). CSV cells starting with `= + - @` are prefixed with `'` (phone-number-like values excepted).
38. **Rule-based accrual** is `allocate-year` (default quota, active employees, skip existing, one
    transaction, audited), with optional pro-rating for people who joined that year and carry-over of unused
    days up to a cap. There is no monthly accrual (the whole year is granted up front) and carried days do not
    expire: HR uses `allocate` with `mode: adjust` for anything else.
39. **Public holiday on a rostered shift counts as leave.** A published roster *shift* takes precedence over a
    public holiday, because the employee was due to work. A holiday without a shift, a roster day off and a
    roster holiday still do not count.

**Overtime**
39. **Pre-approval vs post-claim (open question)**: both are supported with `source`. `request` (default) is
    pre-approval: work date from today to `overtime.requestAheadDays` (60) ahead, and the range must not be
    over yet. `claim` is after the fact: work date from `overtime.claimBackDays` (7) back up to today, the
    range must be over, and it is **validated against attendance** (decision 40). A request that is already
    over must be sent as a claim, and a claim for the future must be sent as a request (both 422). Windows are
    judged in the tenant time zone. A pre-approved request is **not** re-checked against attendance later
    (no "did it really happen" step): the approver decides.
40. **Claim verification** (`overtime.ClaimWindow`): the approved clock-in and clock-out of the work date
    (pending and rejected events never count; `attendance.Service.ClockWindow`) define what may be claimed.
    On a published shift day it is the span from the shift end (or the clock-in, if later) to the clock-out;
    on a roster day off / holiday, a public holiday, or a weekday outside the tenant working week with no
    roster, it is the whole clocked span. The claimed start-end must lie **inside** that span (so claimed
    minutes can never exceed what attendance proves). No approved clock-in and clock-out -> 422 ("submit an
    attendance correction first"); a working day with no published roster -> 422 (the shift end is unknown);
    nothing worked beyond the shift end -> 422. Overlapping claims are refused, so the sum stays inside the
    span. A claim for the time after a night shift keeps the shift's date as `workDate` and may start on the
    next calendar day (the range is tried on the work date, then one day later). Overtime before the shift
    start (early arrival) is not claimable. The verified span is stored as `verifiedMinutes`.
41. **Approval = leave and attendance**: `approverMode` `manager_or_hr` lets the direct manager, HR and tenant
    admin decide, `hr_only` leaves it to HR and tenant admin (managers can read their team, empty inbox);
    nobody decides their own request; single level; reject needs a note; the employee is notified of every
    decision (`overtime.submitted|reviewed|cancelled`). **The optional HR second level is NOT built.**
42. **Cancel**: the employee cancels their own *pending* request. HR / tenant admin cancel any pending request
    and an *approved* one with a note, never their own approved request. **Closed month (decision)**: the MVP
    has no payroll lock, so a month counts as closed once it is over: an approved request whose work date is
    before the first day of the current tenant-local month cannot be cancelled (409), because its summary has
    been exported. `canCancel` already reflects this. Cancelled, rejected requests free their minutes.
43. **Rules (FR-6.3)** live in `overtime_rule`, one live row per tenant (defaults while none is saved: minimum
    30 min, 4 h/day, 40 h/month, round down to 15 min); `PUT /overtime-rules` creates or updates it under a
    lock on the tenant settings row. Validation: monthly cap >= daily cap, minimum <= daily cap. The request
    **windows** are deployment config (`overtime.yml`), not per tenant. Caps and the minimum apply to the
    **requested (unrounded) minutes**; rounding only decides the paid minutes.
44. **Rounding**: `roundingMinutes` 0 (none), 15, 30 or 60 with `roundingMode` `down` (floor) or `nearest`
    (halves round up), applied per request. A request whose paid time would be 0 is refused. `paidMinutes` is
    returned on every request.
45. **Enforcement at submit and at approval**: at submit the minimum, the daily cap (work date) and the
    monthly cap (calendar month of the work date) count the employee's other **pending and approved**
    requests plus this one, inside the transaction with the employee row locked (so two concurrent submits
    cannot both fit under a cap). At approval the same checks run again with the *current* rules and data
    (this request excluded from the totals, others pending + approved included), approved leave that appeared
    meanwhile is re-checked, and `paidMinutes` is recomputed with the current rounding. A request that no
    longer fits cannot be approved (422) but can still be rejected. A cross-midnight range counts entirely on
    its work date.
46. **Other validations**: only active employees; overlap with another pending/approved request of the
    employee (including a range running past midnight) -> 409; approved leave (half days included, via the
    leave `Checker`) on any date the range touches -> 422; a pre-approval request may not overlap the
    employee's published shift of that date. Times use the tenant time zone; a range ending at or before its
    start time ends the next day.
47. **Summary (FR-6.4)**: approved overtime only, grouped by employee for one calendar month of work dates:
    `requestCount`, `computedMinutes`, `paidMinutes` (sum of rounded minutes) and `paidHours`; employees
    without approved overtime are not listed. HR sees everybody, a manager their direct reports; filters by
    department and employee; CSV cells starting with `= + - @` are prefixed with `'`. No payroll calculation.
    Aggregation happens in the service over the month's approved rows, which is fine at MVP scale.

### 3.7 Reports and dashboard

Module `internal/module/report`: read-only, no tables, no migration. All endpoints are for admin, hr and
manager (direct reports only); employees get 403 and platform (SaaS admin) tokens cannot authenticate (401).

| Endpoint | Notes |
|---|---|
| `GET /reports/dashboard?date=YYYY-MM-DD` | headcount (total, active, by status, top 8 departments), today's attendance (`scheduled, present, late, absent, onLeave, pendingApproval`), late list (20, most minutes first), pending approval counts, leave today (count + 20), overtime of the month (approved paid hours, top 20). `date` defaults to today in the tenant time zone |
| `GET /reports/attendance-summary?from&to[&departmentId&employeeId&page&pageSize]` | per employee over at most 62 days, plus `totals` over all matching employees |
| `GET /reports/attendance-summary/export?...&format=csv\|xlsx` | same filters, every employee plus a Total row |
| `GET /reports/leave-summary?from&to[&leaveTypeId&departmentId&employeeId&page&pageSize]` | per employee and leave type over at most 366 days: requests by status (overlapping the range) and approved `daysTaken` inside it; `totals` |
| `GET /reports/leave-summary/export?...&format=csv\|xlsx` | same filters |
| `GET /reports/headcount?asOf=YYYY-MM-DD` | employees employed on `asOf` by department, position, primary work location, employment type and (current) status, plus joiners and leavers of the last 30 days |
| `GET /reports/headcount/export?asOf&format=csv\|xlsx` | flat `section,id,name,count` table |

Design notes: counts are `GROUP BY` queries in the report repository (tenant-scoped, date-bounded, no new
indexes). Attendance figures reuse `attendance.Service.ComputeDays` (the same late / absent / on-leave /
pending rules as `GET /attendance-days`), computed 200 employees at a time so memory stays bounded;
pending approvals reuse `approval.Service.Counts`. Exports are written by `internal/export`: CSV with a UTF-8
BOM and cells starting with `= + - @` prefixed with `'`, or XLSX (excelize stream writer, text and numbers
only, never formulas); an export over 50,000 rows is refused with 400 instead of truncated; every export is
recorded in the audit trail. Filenames are `<report>_<from>_<to>.csv|xlsx` and contain no tenant data.
The existing `GET /overtime-summary/export` and `GET /leave-balances/export` already accept `?format=xlsx`.

### 3.7 Cross-cutting: unified approval inbox

| Endpoint | Who |
|---|---|
| `GET /approvals` (`?kind=leave\|overtime\|attendance_event\|attendance_correction&page&pageSize`) — pending items from the four module inboxes, oldest first, `{kind,id,employeeId,employeeName,summary,submittedAt}` | admin, hr, manager (team) |

Read-only: each source applies its own visibility and approver rules, and decisions stay in the owning
module (`/leave-requests/:id/approve`, `/overtime-requests/:id/approve`, `/attendance-events/:id/approve`,
`/attendance-corrections/:id/approve`). `total` is the exact sum of the source totals. Without `kind` the
merged list only pages through its first 100 items (400 beyond that); filter by `kind` for deeper pages.

### 3.7 Cross-cutting: notifications and consent

All endpoints below take the normal merchant bearer token and work for every role (merchant staff and
mobile employees). A user only ever sees and changes their own rows; another user's id is answered `404`.

| Endpoint | Request | Response `data` |
|---|---|---|
| `GET /notifications` | `?unreadOnly=true&page&pageSize` (newest first) | `{items:[{id,type,title,body,data:{id?,employeeId?},readAt\|null,createdAt}], pagination}` |
| `GET /notifications/unread-count` | | `{count}` |
| `POST /notifications/:id/read` | no body; idempotent | the notification with `readAt` set; `404` when it is not the caller's |
| `POST /notifications/read-all` | no body | `{updated}` |
| `POST /devices` | `{token, platform: android\|ios, appVersion?}`; register or refresh, idempotent by token | `{id, platform, appVersion, lastSeenAt}` (the token is never returned) |
| `POST /devices/unregister` | `{token}` | `{unregistered: bool}` (soft delete; unknown token is not an error) |
| `POST /consents` | `{kind: "location", policyVersion}` | `{id, kind, policyVersion, acceptedAt}`; `201` when new, `200` when that version was already the latest |
| `GET /consents/me` | | `{items:[{id,kind,policyVersion,acceptedAt}], pagination}` latest record per kind |

`type` is one of the `notify.Type*` values (`leave.submitted`, `leave.reviewed`, `overtime.submitted`,
`attendance.pending_approval`, `roster.published`, `payslip.available` (`data.id` = payslip id), ...). `data` carries deep-link ids only. Push payloads
(FCM `data`) are `{type, id?, employeeId?, notificationId}`; the notification text is the push title/body.

Decisions:

- **One Notifier, three sinks.** `notification.Dispatcher` wraps the logging notifier: every message is logged,
  then resolved to active tenant users (`UserIDs`, `EmployeeIDs`, `Roles`, de-duplicated, same tenant only), one
  `notification` row is stored per user, a push goes to each of their active `device_token`s (when FCM is on)
  and an email to the users with an address for the allow-listed types `leave.reviewed`, `overtime.reviewed`,
  `attendance.correction_reviewed`, `roster.published`, `payslip.available` (when SMTP is on).
- **Links are email-only.** `account.invite` and `account.password_reset` are only emailed to `Message.Email`
  (with the link); they are never stored in the center, never pushed, never logged unless `logLinks` is on.
  `Message.Data` is filtered to `id` and `employeeId` before it is stored or pushed.
- **Failures never reach the caller.** `Notify` always returns nil: store, FCM and SMTP errors are logged
  (no tokens, no secrets) and delivery continues. FCM "unregistered / invalid token" answers deactivate the token.
  The dispatcher uses its own context and connection (tenant bound, 20 s budget), not the caller's transaction,
  so a failed insert cannot poison a business transaction. Push and email run with at most 8 concurrent sends and are
  awaited before `Notify` returns (no background goroutines); with providers off the cost is one lookup and one insert.
- **Device tokens.** A token is unique among live rows of a tenant; registering it again by another user of the same
  company moves it, and registering it in another company deactivates it there (shared device). The mobile app should
  call `POST /devices` after sign-in and on every FCM token refresh, and `POST /devices/unregister` on sign-out.
- **Consent.** `consent_record` is an append-only history; the latest record per kind is the state. Only
  `kind=location` exists. With `tenant.requireLocationConsent=true`, `POST /attendance/clock-in|clock-out` return
  `403` with `code: "LOCATION_CONSENT_REQUIRED"` until the employee has accepted any `location` version; the default
  is off. A new policy version does not re-block clock-in (only "never accepted" does); the mobile app compares
  `policyVersion` with its current text and asks again.

### 3.8 Platform security (SaaS Admin)

**Mandatory 2FA (TOTP, RFC 6238).** `POST /platform/auth/login` with the right password never returns
tokens when a second factor applies. It returns `{twoFactor: "verify" | "setup", challengeToken,
challengeExpiresAt}`; the challenge is an HMAC-signed, stateless, 5-minute value that opens only the
`/platform/auth/2fa/*` endpoints.

- `verify` (account already enrolled): `POST /2fa/verify` with the authenticator `code` or one single-use
  `recoveryCode` returns the normal session (`accessToken`, `refreshToken`, `user`).
- `setup` (not enrolled, `requireTwoFactor: true`): `POST /2fa/setup` returns `{secret, otpauthUri}`;
  `POST /2fa/enable` with the first code turns 2FA on and returns the session plus **8 recovery codes, shown
  once** (stored as SHA-256 hashes). Without it the account cannot hold a session: `CheckSession` and
  `refresh` also refuse an unenrolled account, so sessions that predate the rule end at once.
- A code works once (the last accepted 30 s step is stored), codes are throttled with the login limiter
  (5 attempts / 15 min per account, then 429), and every failure, enrollment, recovery-code use and reset is
  written to the platform audit log (`auth.2fa_failed`, `auth.2fa_enabled`, `auth.2fa_recovery_used`,
  `platform_user.two_factor_reset`).
- The TOTP secret is stored encrypted (AES-256-GCM, key from `AUTH_PLATFORM_TOTPKEY`, >= 32 bytes, not the JWT
  secret). Rotating the key makes enrolled secrets unreadable, so staff must be reset and re-enroll.
- Lost phone *and* recovery codes: a super admin calls `POST /platform/users/:id/reset-two-factor` (clears the
  factor, revokes the account's sessions). If every super admin is locked out, an operator runs
  `server platform reset-two-factor --email ops@example.com` against the database.
- Production refuses to start with `auth.platform.requireTwoFactor: false` or a `dev-` TOTP key. The seeded
  dev staff (`db/seed/seed_dev.sql`) simply enroll at their first sign-in.
- Migration `000031_add_platform_user_two_factor` adds `totp_secret`, `totp_enabled_at`, `totp_last_step` and
  `recovery_codes` to `platform_user`. Like the others, its `.down.sql` is a placeholder: the owner adds the
  statements that remove those four columns (see Migrations).

**IP allowlist.** `auth.platform.ipAllowlist` (addresses or CIDR ranges; env
`AUTH_PLATFORM_IPALLOWLIST=203.0.113.7,10.0.0.0/8`) limits the platform portal. It is checked on login, the 2FA
steps, refresh **and on every authenticated platform request** (so a stolen token is useless elsewhere), and
answers 403. Empty = no restriction (set it in production). The client address is the TCP peer unless the
server is told which proxy to believe: behind a load balancer set `server.rest.proxyHeader`
(e.g. `X-Forwarded-For`) and `server.rest.trustedProxies`, otherwise every request appears to come from the
balancer.

**Stricter session.** Platform access tokens live 10 minutes and refresh tokens 12 hours
(`auth.platform.accessTtl` / `refreshTtl`, against 15 min / 30 days for the Merchant Portal); refresh tokens
rotate and a reused one revokes every session of that account. There is no absolute session cap beyond the
refresh lifetime of each token.

### 3.8 Billing and invoices

SaaS billing for the platform (`internal/module/billing`). A price book per plan, one subscription per tenant,
invoices with manual payment confirmation, PDF, CSV/XLSX export and a read-only view for the tenant admin.
Money is whole rupiah (`int64`, currency `IDR`); percentages have two decimals and are applied in basis points
with round-half-away-from-zero.

**SaaS Admin Portal** - base `/api/v1/platform/billing`, platform token, `super_admin` and `finance` only
(`support` gets 403 everywhere; payment reversal is `super_admin` only). Every write is audited
(`platform_audit_log`, `detail = {before, after}`) **inside the write's transaction, so an audit failure rolls
the change back** (fail closed).

| Method and path | Purpose |
| --- | --- |
| `GET`/`PUT /settings` | seller block (`sellerName`, `sellerAddress`, `sellerTaxId`, `bankName`, `bankAccountNumber`, `bankAccountHolder`, `paymentInstructions`), `taxEnabled` (default false), `taxPercent` (default 11), `dueDays` (default 14), `invoicePrefix` (default `INV`). Defaults apply until the first save. |
| `GET /summary` | `counts` (draft, issued, paid, void, overdue), `totals` per status, `outstanding`, `overdue`, `paidThisMonth` |
| `GET`/`POST /plan-prices`, `GET`/`PUT`/`DELETE /plan-prices/:id` | effective-dated price versions (`planId`, `monthlyPrice`, `annualPrice`, `perEmployeePrice`, `includedEmployees`, `effectiveFrom`, `note`). A version in force is immutable (add a new one); only future versions can be edited or soft-deleted. The price of a date is the version with the greatest `effectiveFrom` not after it. |
| `GET /subscriptions`, `GET`/`PUT /tenants/:tenantId/subscription` | `planId`, `billingCycle` monthly\|annual, `startDate`, `nextInvoiceDate`, `status` trial\|active\|past_due\|cancelled, `customMonthlyPrice` (annual = 12x), `discountPercent` + `discountReason` (reason required), `trialEndsAt` |
| `POST /subscriptions/mark-past-due?dryRun=` | marks active subscriptions of tenants with an overdue invoice `past_due`; nothing else |
| `GET`/`POST /invoices`, `GET`/`PUT /invoices/:id` | list (`tenantId`, `status` incl. `overdue`, `from`/`to` on period start, `search` number/company), manual draft, detail, edit draft |
| `POST /invoices/generate?dryRun=` | draft from subscription + usage; `{tenantId, periodStart, periodEnd?}` |
| `POST /invoices/generate-all?dryRun=` | drafts for every active/past_due subscription whose `nextInvoiceDate <= today`; `{periodStart?}`; never issues |
| `POST /invoices/:id/issue` | number, lock, notify; optional `{issueDate, dueDate}` |
| `POST /invoices/:id/void` `{reason}` | draft or issued without payments |
| `POST /invoices/:id/payments` | `{amount, paidAt, method: bank_transfer\|cash\|other, reference, note}` (201) |
| `POST /payments/:paymentId/reverse` `{reason}` | `super_admin` only |
| `GET /invoices/:id/pdf`, `GET /invoices/export?format=csv\|xlsx` | PDF (A4); export with the list filters (formula-safe cells, at most 50000 rows, audited) |

**Merchant Portal** - base `/api/v1/billing`, tenant token, `tenant_admin` only; the tenant always comes from the
token. `GET /plan` (plan, features, cycle, price, discount, included employees, plan cap, next invoice date,
status, trial end), `GET /usage` (`employeeCount` against `includedEmployees` and `maxEmployees`, estimated
overage), `GET /invoices` (issued, paid and void only), `GET /invoices/:id`, `GET /invoices/:id/pdf`. Drafts and
other tenants' invoices are 404 (never 403). Reading an invoice detail or PDF writes a tenant audit entry
(`entityType=invoice`, `action=tenant_read`) and fails closed.

**Generation math (whole periods, no proration).** Price version in force on `periodStart`. Line 1: plan price
of the cycle (`monthlyPrice`, `annualPrice`, or `customMonthlyPrice` x 1 / x 12). Line 2 (if any): negative
discount line, `discountPercent` of line 1. Line 3 (if any): `max(0, employees - includedEmployees)` x
`perEmployeePrice`, per invoice period. `employees` is the tenant's live, non-terminated employee COUNT at
generation time (billing never reads employee records; it cannot reconstruct a past period end). Tax =
`taxPercent` of the subtotal when `taxEnabled`, else 0; the percent is stored on the invoice. Generating
moves the subscription's `nextInvoiceDate` to the day after the period; voiding the invoice moves it back. A
generated, non-void invoice for the same tenant and exact period blocks a second one (409).

**Status machine.** `draft -> issued -> paid`; `draft -> void`; `issued -> void` (only without payments);
`paid -> issued` only by reversing a payment. `void` is final. `overdue` is not stored: it is `issued`, balance
> 0 and `dueDate < today` (Asia/Jakarta), returned as `overdue: true`. Drafts are editable; issued, paid and void
invoices are locked. Partial payments are allowed; a payment above the balance is refused; the invoice becomes
`paid` when the confirmed (non-reversed) payments reach the total. Payments are immutable rows; a reversal marks
the row (`reversed`, reason, who, when). A payment or void that leaves a tenant with no overdue invoice returns a
`past_due` subscription to `active`.

**Numbering.** `PREFIX-YYYY-NNNNNN` (e.g. `INV-2026-000123`), sequential per calendar year of the issue date,
assigned only at issue. There are no DB constraints, so `invoice_counter` (one row per year) is read and advanced
inside the issuing transaction while holding `pg_advisory_xact_lock(<billing key> | year)`: concurrent issuers of the
same year queue on the lock, the counter row is created on first use, and a rolled-back issue (for example an
audit failure) rolls the counter back, so there are no gaps or duplicates. The invoice row is also locked
(`SELECT ... FOR UPDATE`) so one draft cannot be issued twice, and a final duplicate-number check guards the
write. A void invoice keeps its number.

**Notification.** Issuing sends `billing.invoice_issued` to the tenant's `tenant_admin` users through the
dispatcher (in-app, push, `Data.id` = invoice id). The text carries the invoice number only, no amounts. The
notification is sent after the commit and a failure is only logged: it never fails the issue.

**Limits.** No online payment (a platform admin confirms bank transfers by hand). No automatic suspension: an
overdue invoice only offers `past_due` on the subscription; suspending a tenant stays a manual action in tenant
management, and a subscription change does not change the tenant's plan or employee cap there. No dunning or
reminder emails, no credit notes, no proration, no multi-currency, no payment gateway webhooks, no
recurring-schedule worker (an admin runs `generate-all` and issues the drafts). Seed data:
`db/seed/seed_dev.sql` (ACME on BUSINESS, one paid and one issued fake invoice).

### 3.8.1 Plan catalog, self-serve subscriptions and DOKU virtual accounts

Migrations `000056`-`000060` add the plan catalog (`plan.kind`, `sort_order`, `selfie_retention_days`), the
self-serve period and Enterprise contract fields on `tenant_subscription`, `invoice.purpose` / `plan_id` /
`billing_cycle` / `expires_at`, and two tables, `virtual_account_payment` and `payment_notification`.
Migrations stay DDL-only: the catalog rows come from the seed command, not a migration.

**Seed the catalog** after `db migrate up`, in every environment (production included) and on every deploy:

```bash
make seed-plans                 # = go run ./cmd/server billing seed-plans
./server billing seed-plans     # with the built binary (needs only the database config)
```

It upserts GRATIS, STARTER, BASIC, GROWTH, PRO and ENTERPRISE by plan code in one transaction
(`billing.SeedCatalog`): a missing plan is created with its fixed id (`7a110000-…-00000000000{1..6}`); an
existing live plan keeps its id and gets the catalog's name, description, cap, features, kind, order and
selfie retention, and is set active again. The launch price version (effective 2026-01-01, ids
`7a120000-…-00000000000{1..5}`) is created when missing and corrected when its amounts differ. Price versions
added in the Admin Portal are never touched, nothing is deleted, and a second run changes nothing. Edit the
catalog in `internal/module/billing/seed_catalog.go`.

| Plan | Employees included / cap | Monthly | Annual (per year) | Overage / employee / month | Selfie retention |
| --- | --- | --- | --- | --- | --- |
| GRATIS | 5 / 5 (employee data + attendance only) | 0 | 0 | none | 30 days |
| STARTER | 10 / 150 | 350.000 | 3.600.000 | 35.000 | 180 days |
| BASIC | 20 / 150 | 600.000 | 6.000.000 | 30.000 | 180 days |
| GROWTH | 50 / 150 | 1.250.000 | 13.200.000 | 25.000 | 365 days |
| PRO | 100 / 150 | 2.300.000 | 24.000.000 | 23.000 | 365 days |
| ENTERPRISE | contract | contract | contract | contract | 365 days |

Lifecycle: sign-up starts a 30-day trial (every feature, up to 100 employees). When it ends, the company moves
to GRATIS: its data is kept, and paid modules answer 403. The merchant feature gate is `billing.FeatureGuard`,
run inside merchant authentication; it covers roster, leave, overtime, payroll and reports. A paid self-serve
plan runs for a period (`periodStart`..`periodEnd`, one month or one year). After it ends the subscription is
`past_due`. After `billing.renewalGraceDays` more days, it lapses to GRATIS. Overage is invoiced monthly in
arrears at the plan's monthly per-employee rate, for annual plans too, from the employee count at billing time.
`GET /billing/usage` suggests an upgrade when the next plan is cheaper (Starter to Basic at 18 employees, Basic
to Growth at 42, Growth to Pro at 93), when the current plan cannot hold the employees, or when a company with
more than 150 employees needs Enterprise.

**Merchant Portal** (`tenant_admin`): `GET /billing/catalog` (plans priced for today's employee count, the banks,
the suggestion), `POST /billing/checkout` `{planId, billingCycle, bank}` (issues the plan invoice and opens a DOKU
virtual account; the same request again returns the open account), `POST /billing/invoices/:id/pay` `{bank}`
(an account for an unpaid checkout or overage invoice). The invoice detail includes `virtualAccount`.

**SaaS Admin Portal**: `PUT /platform/billing/tenants/:tenantId/enterprise` (contract number, dates, terms,
employee cap, optional monthly price and `nextInvoiceDate`), `POST /platform/billing/invoices/:id/mark-paid`
`{paidDate, method?, reference, note}`, `POST /platform/billing/invoices/:id/unmark-paid` `{reason}` (reverses the
payments; both are audited), and `POST /platform/billing/jobs/run`. Enterprise invoices are the ordinary manual
or generated invoices. They never go through DOKU.

**Billing sweep** (`billing.jobs.enabled`, every `billing.jobs.interval` inside `serve`, or
`server billing run-jobs` from an external scheduler). It records and ends trials, marks ended periods past_due
and lapses them, expires unpaid virtual accounts and their checkout invoices (a late payment is still honoured),
issues overage invoices, and marks overdue subscriptions. Every step is idempotent.

**DOKU (SNAP, Virtual Account)**. Sandbox by default (`https://api-sandbox.doku.com`). The client
(`internal/payment/doku`) gets a B2B token (`POST /authorization/v1/access-token/b2b`, `SHA256withRSA` with the
merchant private key over `clientId|timestamp`) and creates the account
(`POST /virtual-accounts/bi-snap-va/v1.1/transfer-va/create-va`, `HMAC-SHA512` with the client secret over
`METHOD:PATH:TOKEN:hex(sha256(minified body)):TIMESTAMP`). DOKU calls two public endpoints, which answer in
DOKU's SNAP JSON shape rather than the app envelope:

- `POST /api/v1/payments/doku/authorization/v1/access-token/b2b` issues DOKU a short-lived access token. DOKU's
  RSA signature is verified with DOKU's public key.
- `POST /api/v1/payments/doku/v1.1/transfer-va/payment` is the payment notification. The bearer token and the
  `HMAC-SHA512` `X-SIGNATURE` over the raw body are verified. The notification is processed once under a row
  lock on the virtual account; a retry gets the same acknowledgement (`2002500`). A wrong amount answers
  `4042513`, an unknown `trxId` answers `4042512`. Every notification is stored in `payment_notification`.

Register both URLs (on the public API host) in the DOKU Back Office. Environment (never put keys in YAML):

| Variable | Meaning |
| --- | --- |
| `BILLING_DOKU_ENABLED` | `true` to offer online payment |
| `BILLING_DOKU_ENVIRONMENT` | `sandbox` (default) or `production` |
| `BILLING_DOKU_CLIENTID` | DOKU Client ID (`BRN-...`) |
| `BILLING_DOKU_CLIENTSECRET` | DOKU secret key (HMAC) |
| `BILLING_DOKU_PRIVATEKEYFILE` | path to the merchant RSA private key (PEM) whose public key is uploaded to DOKU |
| `BILLING_DOKU_DOKUPUBLICKEYFILE` | path to DOKU's public key (PEM), to verify DOKU's token requests |
| `BILLING_DOKU_NOTIFICATIONTOKENSECRET` | at least 32 random characters; signs the tokens issued to DOKU |
| `BILLING_DOKU_BANKS_<BANK>_PARTNERSERVICEID` | the BIN / partner service id DOKU assigned per bank (`BCA`, `MANDIRI`, `BRI`, `BNI`); a bank without one is not offered |
| `BILLING_JOBS_ENABLED` | run the sweep inside `serve` (default `true`) |

## Not built (stubs / skipped)

- A dedicated dashboard endpoint: the merchant dashboard composes the existing list endpoints (employees,
  attendance days, leave calendar, overtime summary, `/approvals`) in the browser. The platform (SaaS Admin)
  dashboard of 3.8 is still not built.

- Shift swap (FR-4.7) — post-MVP, skipped as instructed.
- Excel *import* (exports are CSV or `?format=xlsx`); mobile upload of the attendance proof photo (the endpoint exists).
- SaaS Admin: impersonation, announcements, a full platform dashboard (billing has `GET /platform/billing/summary`). 2FA enrollment shows the key
  and an `otpauth://` link but no QR code image; the IP allowlist is deploy-time config, not editable in the
  portal; denied-network attempts are not audit-logged.
- APNs direct push (iOS receives pushes through FCM), email templates / localisation, notification preferences and quiet hours, email for users without an account, retention / pruning of old notifications and consent withdrawal, a real SMTP/FCM integration test (both providers are only tested against local fakes), S3 storage driver, Redis-backed rate limiter.
- SSO, custom roles, subdomain/email-only tenant discovery (post-MVP per PRD).
- Leave: optional HR second approval level, monthly accrual and expiry of carried-over days, attachment upload as
  a separate step, leave reports beyond the calendar and the balance report. HR may file on behalf only within the
  normal backdating window (`leave.backdateDays`).
- Overtime: optional HR second approval level, automatic post-verification of pre-approved requests against
  attendance, a real payroll month lock (the closed-month rule is "before the current month"), per-tenant request
  windows, overtime before the shift start, overtime multipliers / pay rates, public-holiday rate rules,
  overtime balance or compensatory time off.
- `scripts/seed.sh` (API-based seeder) was not extended for leave; `db/seed/seed_dev.sql` has the demo data.
- Payroll stage 4+: statutory BPJS / PPh 21 (hook only), bank-specific transfer formats (BCA, Mandiri KlikBisnis), TTF fonts in the payslip PDF, encrypted bank account numbers, queued payslip notifications, split-month salary changes (the salary in force on the employee's last day of the month is used), a payroll month lock for approved overtime/leave changes.
- Rollback SQL in `*.down.sql` (owner action, see Migrations).

## Testing

`make test` (`go test -race -count=1 ./...`). Unit tests cover the geofence (Haversine, nearest
fence), clock decisions (in/out of range, mock, accuracy, offline), work-date resolution for night
shifts, late/early/absent computation incl. grace and cross-midnight shifts, shift windows and roster
warnings, template cycles, company-code validation, tenant lifecycle and employee cap, sign-up,
login/enumeration/suspension/rate-limit/device-binding/invite flows, leave (working-day counting incl. holidays, half days, cross-year and roster day offs; balance reserve/commit/release/restore; overlap detection; approver and cancel rules; allocation; calendar scoping; CSV safety; overtime (rounding, cross-midnight durations, minimum / daily / monthly caps at submit and approval, claim-vs-attendance, overlap, leave days, approver and cancel rules incl. closed months, `canDecide` / `canCancel`, summary and CSV, HTTP RBAC and envelope); payroll (calculation: pro-rating, overtime tiers, unpaid leave, absent, floors, rounding, joiners/leavers; run state machine, role denial, tenant isolation, audit on salary read/change, export safety, repository SQL; payslip self-service (own payslips only, approved/locked only, 404 for others and other tenants, audit), payslip PDF rendering and pagination, `payslip.available` notifications that never fail the approval, bank account validation and masking, bank file contents, exclusions and RBAC); the roster `leave_conflict` and attendance `on_leave` integration with the real services; HTTP RBAC, multipart upload and envelope), JWT issuing/verification and portal
separation, CSV import parsing and formula-injection safety, tenant isolation of the data layer, and HTTP
envelope/auth/RBAC behaviour; notifications (recipient resolution by user / employee / role, de-duplication, tenant isolation, own-rows-only read/mark-read, email-only link types, data allow-list, email allow-list, failure isolation, invalid-token deactivation), device-token register/refresh/move/unregister incl. cross-tenant, FCM (JWT signing, token caching, error mapping) and SMTP (envelope, auth, header-injection safety) against local fake servers, consent history and the clock-in consent gate, and notification config validation. FCM and SMTP are not exercised against the real services. Repository integration tests against a live PostgreSQL are not included.
