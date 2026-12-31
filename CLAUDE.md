# CLAUDE.md

Inventory + finance + HR system for a small Indonesian F&B business. React 19 (Vite) in `client/`, Go (chi, pgx/v5, sqlc, golang-migrate) in `server-go/`, PostgreSQL. The old Node backend has been removed and survives only in git history.

**Read the detail files before working in an area. They are the source of truth:**
- [docs/claude/domain-rules.md](docs/claude/domain-rules.md): every accounting/stock/HR/payroll invariant in full
- [docs/claude/tables.md](docs/claude/tables.md): what each table means
- [docs/claude/api.md](docs/claude/api.md): endpoints, daily tasks/notifications/KPI, HR document generation
- [docs/claude/frontend.md](docs/claude/frontend.md): pages/routes/roles, shared components, HR nav, `api.js`
- [docs/claude/roles.md](docs/claude/roles.md): role gates and branch-operator scoping

## Commands
```bash
start.bat                                   # both dev servers (Windows)
cd client && npm run dev | build | lint     # :5173
cd server-go && go run ./cmd/api            # :5000
go test ./...                               # hits the REAL DB (see fixtures below)
migrate -path migrations -database "$DATABASE_URL" up | down 1
migrate create -ext sql -dir migrations -seq <name>
sqlc generate                               # verify-hr.bat fails on `sqlc diff`
go run ./cmd/reset-password <user> <pass>
go run ./cmd/seed-hr | ./cmd/seed-month-attendance -month=YYYY-MM | ./cmd/seed-attendance-cuts -month=YYYY-MM [-clean]
```
Env: `server-go/.env` (DB_HOST/PORT/NAME/USER/PASSWORD, JWT_SECRET, PORT=5000). `DATABASE_URL=postgres://user:pass@host:port/db`. Dev login `admin`/`admin123`.

## Layout
`server-go/cmd/api` wires the router. `internal/handler` has one file per domain, `internal/service` holds business logic, `internal/middleware` does auth/roles/device-key/ratelimit, `internal/policy` (+ `catalog/`, one file per policy) is the policy registry, `internal/db` is sqlc output, `queries/` has the sql, `migrations/` builds a fresh DB. Flow: page → `api.js` (Axios+JWT) → chi → handler → sqlc → pgx.

## sqlc
- Never edit `internal/db/*.go` (except `pool.go`). Change `queries/*.sql` and regenerate.
- Use `sqlc.arg(name)` / `sqlc.narg(name)`. Optional `($1::x IS NULL OR …)` filters need `narg`. Keywords can't be names (`from_date`, `page_limit`).
- sqlc types expressions as non-null: wrap `CASE`-without-`ELSE`, `->>`, and `NULL::text` in `COALESCE(…,'')::text` (client uses `||`, not `??`). Cast aggregates and totals (`MIN(d)::date`, `(a-b)::bigint`).
- `RETURNING *` / `SELECT *` return the table model. A column list creates a `…Row` type.

## Frontend conventions
Local `useState` only (no Redux or Context), fetch in `useEffect`. All UI text is Indonesian. Money via `Intl.NumberFormat('id-ID',{style:'currency',currency:'IDR'})`.
- Row actions go in `RowActions` (gear menu), never a button strip. Employee fields use `EmployeePicker`, never a `<select>` of the roster. Use `getAllEmployees()` for the full list (the API caps at 100, default 25, `{data,page,limit,total}` envelope).
- Status pills tag only the anomaly (Nonaktif, Non-Stok, Kontrak…), never the normal state.
- Approval/request screens show the employee photo (`EmployeePhoto`/`EmployeeRefCard`).
- Gate buttons with `roles.js` helpers (`isAdminRole()`, `canApprove()`…), never `role === 'admin'`, or superuser loses access.
- Refresh token is an httpOnly cookie only, never in JS.
- Labels: leave = "Libur", public holiday = "Libur Nasional", closed branch = "Tutup".

## Critical invariants (summaries; full text in domain-rules.md)
**Money/ledger**
- Money is BigInt cents, never NUMERIC/FLOAT. UUID PKs, TIMESTAMPTZ UTC, hard deletes only.
- Only `service.Post` writes `accounts.balance`. Trial balance drift must stay empty.
- Vendor payable: `service.VendorPayableAccountID()`, never account 20100 directly.
- Parent account total = own balance + children (division expense accounts hold both).
- Period P&L has ONE definition: `handler.plActivityByAccount` / `plAmountSQL` (guarded by tests). Branch/division ownership comes from the chart-of-accounts walk (`accountBranchOwnerSQL`, `accountDivisionOwnerSQL`).
- A dispatch creates a mirror expense invoice. Aggregates must count exactly one side. Purchase-price views filter `dispatch_id IS NULL`.
- Pembelanjaan Harian is its own table (Cr Kas Kecil, no payable). Invoice-based aggregates don't see it, so "everything bought" must union both. Kas Kecil ≠ till (`cash_day_counts`). Never merge them.
- Reversals always unwind at **stored/frozen** values (conversion_factor, category, petty-cash account, allocations), never today's catalogue.
- Payment date = when cash moved. Account ranges matter: `GetNextInventoryAccountNumber` is MAX+1 over 11000-19999.

**Stock**
- `items.units` runs largest→smallest, so the base unit is the LAST entry. Inventory is stored in the base unit. FIFO does no conversion.
- Every stock change writes `stock_history` (manual: `recordManualStockMove`). Depleted lots are kept (`depleted_at`) with `inventory_lot_consumptions`.
- Opname corrections are append-only rows (`is_correction`).

**HR/payroll** (read domain-rules.md before touching any of this)
- Daily rate = base ÷ 26. Uang makan (`daily_allowance`) and the holiday extra never enter gross/net.
- Keep `service.GenerateLines` and `handler.regenerateSingle` in step. Generated lines are frozen. "Perbarui Potongan" (`RefreshPeriodDeductions`) catches them up.
- Payroll is posted via the `payroll_postings` queue only, never from the frontend.
- Overtime uses the per-employee multiplier via `LoadMultipliers(...).ForEmployee(...)`.
- Leave/points/payroll periods use the cut-off window (`PointPeriod`, `LeavePeriodOf`), not the calendar month. Weekend leave costs 2. Alpha draws on the leave allowance, then pay.
- Every day is a work day. Only `branch_closures` excuse one. Public holidays affect pay only.
- Leave in/out of attendance goes through leave requests, never a raw status flip.
- Kiosk punch time is server time (`age_ms`). Never trust the device timestamp.
- Grades: `GradeScale.Resolve` + `GradedComponentAmount`. Service Charge is a per-branch pot.
- Policies: conditions are code in `policy/catalog` (must not import service/handler), state is in the DB.

**Roles**: `superuser` bypasses every gate via `hasRole`. Never list it in a gate. `RestrictHRRole` and `RestrictBranchOperator` are allowlists (closed by default). Every branch-operator route must use `scopedBranch(r)` or `requireEmployeeInScope`.

**Tests**: handler tests hit the live DB. Name fixture accounts `<Prefix> <8 hex>` so `TestMain` sweeps them.

## Deploy
Ubuntu 22.04, PM2 runs `server-go/api` (`deploy/ecosystem.config.cjs`, from the example), Nginx proxies `/api/`→5000 and serves `client/dist/` and `/uploads/`. Certbot. `deploy/backup.sh` does daily pg_dump + uploads, 30 days. Uploads in `/var/www/inventory-app/uploads` (`UPLOADS_DIR`).

When adding a new rule, put the full text in `docs/claude/domain-rules.md` and at most a one-line summary here.
