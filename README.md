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
    isolation_test.go         cross-module tenant isolation tests against the real repositories
```

## Running

Requirements: Go 1.26 (the module pins `go 1.26.1`; with `GOTOOLCHAIN=auto` an older `go` downloads it)
and PostgreSQL 14+.

```bash
cp .env.example .env                      # optional; set DATABASE_MAIN_PASSWORD, JWT secrets
createdb hr                               # once
make migrate-up                           # or rely on database.main.autoMigrate=true at serve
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

`db/migrations/postgres/000001…000031_<verb>_<table>` — one table per pair, singular snake_case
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
`attendance.pending_approval`, `roster.published`, ...). `data` carries deep-link ids only. Push payloads
(FCM `data`) are `{type, id?, employeeId?, notificationId}`; the notification text is the push title/body.

Decisions:

- **One Notifier, three sinks.** `notification.Dispatcher` wraps the logging notifier: every message is logged,
  then resolved to active tenant users (`UserIDs`, `EmployeeIDs`, `Roles`, de-duplicated, same tenant only), one
  `notification` row is stored per user, a push goes to each of their active `device_token`s (when FCM is on)
  and an email to the users with an address for the allow-listed types `leave.reviewed`, `overtime.reviewed`,
  `attendance.correction_reviewed`, `roster.published` (when SMTP is on).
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

## Not built (stubs / skipped)

- A dedicated dashboard endpoint: the merchant dashboard composes the existing list endpoints (employees,
  attendance days, leave calendar, overtime summary, `/approvals`) in the browser. The platform (SaaS Admin)
  dashboard of 3.8 is still not built.

- Shift swap (FR-4.7) — post-MVP, skipped as instructed.
- Excel *import* (exports are CSV or `?format=xlsx`); mobile upload of the attendance proof photo (the endpoint exists).
- SaaS Admin: impersonation, announcements, invoices/billing, platform dashboard. 2FA enrollment shows the key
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
- Rollback SQL in `*.down.sql` (owner action, see Migrations).

## Testing

`make test` (`go test -race -count=1 ./...`). Unit tests cover the geofence (Haversine, nearest
fence), clock decisions (in/out of range, mock, accuracy, offline), work-date resolution for night
shifts, late/early/absent computation incl. grace and cross-midnight shifts, shift windows and roster
warnings, template cycles, company-code validation, tenant lifecycle and employee cap, sign-up,
login/enumeration/suspension/rate-limit/device-binding/invite flows, leave (working-day counting incl. holidays, half days, cross-year and roster day offs; balance reserve/commit/release/restore; overlap detection; approver and cancel rules; allocation; calendar scoping; CSV safety; overtime (rounding, cross-midnight durations, minimum / daily / monthly caps at submit and approval, claim-vs-attendance, overlap, leave days, approver and cancel rules incl. closed months, `canDecide` / `canCancel`, summary and CSV, HTTP RBAC and envelope); the roster `leave_conflict` and attendance `on_leave` integration with the real services; HTTP RBAC, multipart upload and envelope), JWT issuing/verification and portal
separation, CSV import parsing and formula-injection safety, tenant isolation of the data layer, and HTTP
envelope/auth/RBAC behaviour; notifications (recipient resolution by user / employee / role, de-duplication, tenant isolation, own-rows-only read/mark-read, email-only link types, data allow-list, email allow-list, failure isolation, invalid-token deactivation), device-token register/refresh/move/unregister incl. cross-tenant, FCM (JWT signing, token caching, error mapping) and SMTP (envelope, auth, header-injection safety) against local fake servers, consent history and the clock-in consent gate, and notification config validation. FCM and SMTP are not exercised against the real services. Repository integration tests against a live PostgreSQL are not included.
