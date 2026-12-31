# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

---

## Project Overview

**Inventory App** — a full-stack inventory and financial management system for a small F&B business. Built for Indonesian locale (IDR currency, `id-ID` formatting). React frontend, **Go** backend, PostgreSQL. (The original Node/Express backend has been removed; it survives only in git history.)

---

## Repository Structure

```
inventory-app/
  client/          React 19 SPA (Vite)
  server-go/       Go backend
  uploads/         Uploaded files in development (gitignored; UPLOADS_DIR overrides)
  deploy/          PM2 config, Nginx config, backup script
  start.bat        Windows: launches both dev servers
```

---

## Development Commands

### Start Dev Servers (Windows)
```batch
start.bat          # Launches both frontend + backend in separate cmd windows
```

### Frontend
```bash
cd client
npm run dev        # Vite dev server → http://localhost:5173
npm run build      # Production build to client/dist/
npm run lint       # ESLint (flat config, ESLint 9)
npm run preview    # Preview production build
```

### Go Backend
```bash
cd server-go
go run ./cmd/api         # Dev server → http://localhost:5000
go build -o api ./cmd/api  # Build binary
go test ./...            # Run tests — NOTE: integration tests hit the real DB

# Migrations (golang-migrate CLI required)
migrate -path migrations -database "$DATABASE_URL" up      # Apply all
migrate -path migrations -database "$DATABASE_URL" down 1  # Roll back one
migrate create -ext sql -dir migrations -seq <name>        # New migration
```

### Database
```bash
# A fresh database is built entirely by the migrations (001_initial onward)
migrate -path server-go/migrations -database "$DATABASE_URL" up

# Reset admin password
go run ./server-go/cmd/reset-password <username> <new-password>

# Seed HR dev data (positions, employees, wage structures, work schedule, holidays, policy)
go run ./server-go/cmd/seed-hr

# Seed a full month of attendance covering every anomaly + performance policy,
# then create that month's payroll period and generate its lines
go run ./server-go/cmd/seed-month-attendance -month=2026-07
go run ./server-go/cmd/seed-month-attendance -components=false -payroll=false  # attendance only

# Sandbox for the late/early pay cut: 11 SIM-CUT employees (Rp 60.000/day) on real shifts,
# one scenario each, plus that month's payroll lines — prints expected vs. frozen cut
go run ./server-go/cmd/seed-attendance-cuts -month=2026-10
go run ./server-go/cmd/seed-attendance-cuts -clean   # remove every SIM-CUT row
```

---

## Architecture: Go Backend

### Stack
| Layer | Tool |
|---|---|
| HTTP router | `chi` |
| DB driver | `pgx/v5` |
| Query layer | `sqlc` (generates typed Go from `.sql` files) |
| Migrations | `golang-migrate` (SQL up/down files) |
| Auth | `golang-jwt/jwt` |
| File upload | stdlib `multipart` |
| Excel parsing | `excelize` |
| Config | `godotenv` |
| Process manager | PM2 (unchanged, points at Go binary) |

### Directory Layout (`server-go/`)
```
server-go/
  cmd/
    api/main.go            # Entry point, router wiring, server startup
    reset-password/main.go # Admin password reset utility
    seed-hr/main.go        # Dev-only HR seed (positions, employees, wage structures, holidays, policy)
  internal/
    db/                    # sqlc-generated query functions (do not edit manually)
    handler/               # HTTP handlers, one file per domain
      auth.go
      users.go
      items.go
      inventory.go
      invoices.go
      stock_transfers.go
      stock_opname.go
      dispatches.go
      recipes.go
      productions.go
      sales.go
      pos_import.go
      branches.go
      accounts.go
      account_adjustments.go
      reports.go
      stats.go
      activity_log.go
      enumerations.go
      invoice_templates.go
      vendors.go
      warehouses.go
      hr_employees.go
      hr_wages.go
      shifts.go
      hr_import.go
      attendance.go
      attendance_device.go
      attendance_fingerprint.go
      attendance_settings.go
      performance.go
      leave.go
      kasbon.go
      payroll.go
      payslip.go
    middleware/
      auth.go              # JWT validation, requireAdmin, requireManager
      device_auth.go       # X-Device-Key auth for fingerprint/face devices
      ratelimit.go
    policy/                # Policy registry engine: Register, Evaluate, cache, Sync, Save
      catalog/             # Business policies, ONE FILE PER POLICY (kasbon.go, …)
    service/               # Business logic (FIFO deduction, CoA updates, unit conversion)
      inventory.go
      accounts.go
      pos_import.go
      hr_employees.go
      hr_import.go
      attendance.go
      attendance_reconcile.go
      attendance_state.go
      fingerprint_parser.go
      kasbon.go
      leave.go
      payroll.go
      payslip.go
      performance.go
  migrations/              # 001_initial.up.sql / .down.sql, etc.
  queries/                 # Raw .sql files that sqlc reads
  sqlc.yaml
  go.mod
```

### sqlc conventions
- `internal/db` is **generated** — `sqlc generate` must reproduce it byte for byte, and `verify-hr.bat` stops on `sqlc diff`. Change the `.sql` file, never the `.go`. The only hand-written file there is `pool.go` (pool setup and `Queries.Savepoint`)
- Name parameters with `sqlc.arg(name)` / `sqlc.narg(name)` (nullable) instead of leaving `$n` to become `Column1`. SQL keywords cannot be names: use `from_date`/`to_date`, `page_limit`/`page_offset`
- An optional filter written `($1::text IS NULL OR …)` needs `sqlc.narg` — a plain `string` param is never NULL, so an unset filter matches nothing
- sqlc cannot infer a nullable output from an expression (`CASE` without `ELSE`, `->>` lookups, `NULL::text` in a `UNION`); it types them as non-null and the scan fails at runtime on the first NULL. Wrap them in `COALESCE(…, '')::text` and treat `''` as "none" in the client (`||`, not `??`). Cast aggregates (`MIN(date)::date`) and computed totals (`(a - b)::bigint`) explicitly, or they come out as `interface{}` / `int32`
- To get the table model back from a single-table query, use `RETURNING *` / `SELECT *`; an explicit column list produces a separate `…Row` type

### Request Flow
```
React page → api.js (Axios + JWT) → Chi router (auth middleware) → handler → sqlc query → pgx → PostgreSQL
```

---



## Frontend (React)

### Pages (`client/src/pages/`)
| Page | Route | Admin only |
|---|---|---|
| Dashboard | `/` | No (operational overview; `staff` gets StaffDashboard and `hr` gets HRDashboard instead) |
| StaffDashboard | `/` for the `staff` role | Shortcuts (purchasing, transfer, dispatch) + the pending daily-task board |
| Login | `/login` | — |
| Profile | `/profile` | No |
| ActivityLog | `/activity` | Yes |
| Inventory | `/inventory` | No |
| InventoryForm | `/inventory/new`, `/inventory/:id/edit` | No |
| StockHistoryPage | `/inventory/:id/history` | No |
| Items | `/items` | Yes |
| ItemForm | `/items/new`, `/items/:id/edit` | Yes |
| Invoices | `/invoices` | No |
| InvoiceForm | `/invoices/new`, `/invoices/:id/edit` | No |
| InvoiceDetail | `/invoices/:id` | No |
| Templates | `/templates?tab=pembelanjaan\|invoice\|pengiriman` | Yes |
| Vendors | `/vendors` | Yes |
| VendorHistory | `/vendors/:id/history` | Yes |
| Warehouses | `/warehouses` | Yes |
| Branches | `/branches` | Yes |
| Accounts | `/accounts` | Yes |
| Users | `/users` | Yes |
| StockTransfers | `/transfers` | No |
| TransferDetail | `/transfers/group/:id` | No |
| Dispatch | `/dispatch` | No |
| DispatchDetail | `/dispatch/:id` | No |
| StockOpname | `/stock-opname` | No |
| StockOpnameDetail | `/stock-opname/:id` | No |
| Enumerations | `/enumerations` | No |
| Recipes | `/recipes` | No |
| Productions | `/productions` | No |
| Sales | `/sales` | No |
| SalesImport | `/sales/import` | No |
| DailyPurchases | `/daily-purchases` | No (cancel: Yes) |
| DailyPurchaseForm | `/daily-purchases/new` | No |
| DailyPurchaseTemplates | `/daily-purchase-templates` | No |
| PettyCash | `/petty-cash` | No (recording counts: Yes) |
| CashTracking | `/cash-tracking` | No (recording counts: Yes) |
| Setoran | `/setoran` | No (recording: Yes) |
| ExpenseReport | `/expense-report` | Yes |
| ExpenseSummary | `/reports/expense-summary` | Yes |
| DailyReport | `/reports/daily` | Yes |
| FinancialReport | `/reports/financial` | Yes |
| FinancialStatement | `/reports/statement` | Yes — **not in the menu**: reached from the "Dokumen / Cetak" button on FinancialReport, which passes its period as `?start_date=&end_date=` |
| ProfitLossComparison | `/reports/profit-loss` | Yes (P&L with one column per month or year) |
| InventoryValueReport | `/reports/inventory-value` | Yes |
| PriceChangeReport | `/reports/price-changes` | Yes |
| UsageTrendReport | `/reports/usage-trend` | Yes |
| StockMovementReport | `/reports/stock-movement` | Yes (item × day matrix of stock change: opname only, or opname + dispatch usage) |
| AccountAdjustments | `/account-adjustments` | Yes |
| NonStockItemDetail | `/items/history/:id` | Yes |
| StockItemDetail | `/items/stock/:id` | Yes |
| Employees | `/hr/employees` | Manager+ (rows tinted by employment type: kontrak blue, masa percobaan amber; the legend chips filter by type) |
| ProbationTracking | `/hr/probation` | HR roles ("Masa Percobaan": days left, attendance during probation, daily cash pay + history; cancel a payment: manager) |
| EmployeeForm | `/hr/employees/new`, `/hr/employees/:id/edit` | Manager+ |
| EmployeeDetail | `/hr/employees/:id` | Manager+ |
| Positions | `/hr/positions` | Manager+ |
| WageComponents | `/hr/wage-components` | Manager+ (also hosts the grade scale editor, `GradeScaleEditor.jsx`) |
| PositionWageTemplates | `/hr/wage-templates` | HR roles (per-position wage template + bulk apply) |
| OvertimeSettings | `/hr/overtime-settings` | HR roles view; admin/manager save ("Pengaturan Lembur": the **default** overtime multiplier for new employees, `payroll_settings.overtime_multiplier`, 1–5, 2.5 since migration 105). **Overtime is priced per employee** (migration 105): `employees.overtime_multiplier` (1–5), overtime per hour = hourly rate (base ÷ 26 ÷ branch hours) × that. Set in onboarding (Kepegawaian step, prefilled from the default; `overtime_multiplier` on `POST/PUT /api/hr/employees`, omitted = default on create / unchanged on update; HR import takes the default) and edited on the employee's Gaji tab (`PUT /api/hr/employees/{id}/overtime-rate`, HR roles, logged). The Gaji tab shows the rate from `GET …/wage` → `overtime`. Every payroll path takes it through `LoadMultipliers(...).ForEmployee(...)` (generation, `regenerateSingle`, `ReviewLine`, refresh, line detail) — use that, never the bare global, for an overtime amount. The multiplier is not frozen on payroll lines: changing it (Gaji tab or employee edit) re-prices the employee's **open** lines in the same transaction (`service.ResyncOvertimeOnOpenLines`); closed periods keep what they paid. **Overtime hours on a generated line follow the approved requests** (migration 108, `service/payroll_overtime.go`): `payroll_lines.overtime_request_hours` is the approved total the line was last synced to, so `overtime_hours − overtime_request_hours` is the reviewer's correction. Approving (single or bulk, both via `handler.approveOvertimeInTx`), cancelling or deleting an approved request re-prices the employee's open lines at once, moving the hours by the change in approved hours only; "Perbarui Potongan" does the same sync; regenerating a line keeps its overtime days and the hour correction (`service.KeptOvertime`). A reviewed line whose net moves is unreviewed. A request dated in a closed period never reaches payroll |
| HRImport | `/hr/import` | Manager+ |
| AttendanceDashboard | `/hr/attendance` | Manager+ |
| FingerprintImport | `/hr/attendance/import` | Manager+ |
| AttendanceSettings | `/hr/attendance/settings` | Manager+ |
| FaceDashboard | `/hr/face` | Manager+ |
| FaceUnregistered | `/hr/face/unregistered` | Manager+ |
| ServiceCharge | `/hr/service-charge` | HR roles (per-branch Service Charge pot for the month, set before evaluation; live split preview) |
| PerformanceDashboard | `/hr/performance` | Manager+ (shows each employee's Service Charge share beside the score) |
| PerformancePolicies | `/hr/performance/policies` | Manager+ |
| PolicyRules | `/hr/policies` | HR roles ("Aturan Kebijakan": every registered HR policy — on/off, parameters, per-rule Wajib / Peringatan / Nonaktif) |
| LeaveRequests | `/hr/leave` | Manager+ |
| KasbonDashboard | `/hr/kasbon` | Manager+ |
| KasbonForm | `/hr/kasbon/new` | Manager+ |
| KasbonDetail | `/hr/kasbon/:id` | Manager+ |
| PayrollDashboard | `/hr/payroll` | Manager+ |
| PayrollPeriodDetail | `/hr/payroll/:id` | Manager+ |
| AttendanceCutSimulator | `/hr/payroll/attendance-cut` | Manager+ (calculator for the late/early pay cut, linked from PayrollDashboard) |
| HRSettings | `/hr/settings` | HR roles (company data, signatory, document numbering, payslip/attendance config + quick links) |
| OnboardingWizard | `/hr/onboarding` | HR roles (animated multi-step: creates employee + uploads signed docs) |
| DocumentGenerator | `/hr/documents` | HR roles (generate PKWT/PKWTT/Surat Peringatan/Paklaring as DOCX/PDF) |
| HRDashboard | `/` for the `hr` role | Shortcut map of every HR page — replaces the operational dashboard |
| BranchOperatorDashboard | `/` for the `branch_operator` role | Absensi, Koreksi Kehadiran, Pengajuan, Kasbon — the role's whole app |
| StaffKPI | `/hr/kpi` | HR roles (daily-task definitions + staff KPIs + monthly scorecards) |

### Templates page
All three template kinds — Pembelanjaan Harian, Invoice, Pengiriman — are managed on **one** page (`pages/Templates.jsx`, tabs in `pages/templates/`), not three. They were three pages under two different menus, which fit the API layout rather than the way they are used: a template is set up once and revised occasionally, and the same shopping run often exists as both a daily-purchase and an invoice template. The old paths (`/invoice-templates`, `/dispatch-templates`, `/daily-purchase-templates`) survive as redirects to `/templates?tab=…`, since they are linked from the pages that consume the templates.

The three lists stay three tables — an invoice template carries a type, a dispatch template a destination — but the chrome (`templates/shared.jsx`) and the master data are shared: items, warehouses, vendors and branches are fetched **once** by the shell and passed down, and each panel filters `is_stock` locally instead of issuing its own `getItems({is_stock})` calls. All three panels stay mounted (inactive ones `hidden`), so peeking at another tab cannot discard a half-filled form and the per-tab counts are real rather than "loaded so far".

### Components (`client/src/components/`)
- `CurrencyInput.jsx` — IDR currency input with formatting
- `Icon.jsx` — inline SVG glyphs (Lucide geometry, ISC) sized and coloured by prop/`currentColor`; used by the onboarding wizard. Prefer these over emoji, which render at platform-dependent sizes and cannot take a colour
- `ItemPriceBreakdown.jsx`, `UnitConversion.jsx`
- `RowActions.jsx` — **the** per-row action control in tables: one gear button whose menu (portalled, fixed, flips upward, keyboard-navigable) holds the row's actions as `{label, onClick | to | href, danger?, disabled?, title?}` (falsy entries skipped). A table row never carries a strip of Edit/Hapus/… buttons; inline-edit Simpan/Batal stay visible while editing. Card layouts (Persetujuan's Kartu view, Kas pages) keep their buttons
- **Indicators tag only the anomaly.** A status pill is shown for the exception and left blank for the normal state — Nonaktif (not Aktif), Non-Stok (not Stok), Belum (face not enrolled), Kontrak/Percobaan (not Tetap), attendance not Hadir, punch source not face, roster not arrived/upcoming, import rows not Valid. Lifecycle statuses (invoice payment, leave/kasbon/payroll/THR status) are data, not indicators, and stay shown
- `SearchSelect.jsx` — type-to-filter picker (keyboard-navigable combobox) for lists too long for a `<select>`, loaded client-side
- **Employee photo on every approval and request** (Dec 2026): whoever approves or files a request must see the employee's photo. `EmployeePhoto.jsx` (large photo, same face-photo → HR-photo → initial fallback as `PersonAvatar`) and `EmployeeRefCard.jsx` (photo + name + code) are the pieces; `EmployeePicker showPhoto` puts the card under the field on request forms. `GET /api/hr/requests`, the bulk-approval preview and `ListKasbons` return `photo_path` / `face_photo_path` (kasbon: `employee_photo_path` / `employee_face_photo_path`) for this. Persetujuan has a Tabel / Kartu view (`approvals.view` in localStorage; cards by default under 640px): one card per request with Tolak / Setujui at the bottom, a near-full-screen card on phones, deliberately no swipe gestures. A new approval or request screen follows the same rule
- `EmployeePicker.jsx` — **the** employee field: every form that picks an employee uses it (kasbon, leave, overtime, permits, manual penalty, document generator). Searches `GET /api/hr/employees?q=&limit=10` as you type (debounced; active only unless `params={{status:'all'}}`), shows the top 10 with photos (`PersonAvatar`), and floats the list in a portal (fixed position, flips upward) so it never grows a page or gets clipped in a modal. A preset value is resolved with `?id=` on the list endpoint, which keeps the branch-operator scope. Never load the roster into a `<select>` — `getEmployees()` returns only the first 25, which is how a preset employee used to show up blank
- `NotificationBell.jsx` — navbar bell (sits left of the user block); polls `/api/notifications` every 2 min and on every navigation

### HR navigation
The HR menu is grouped by **function**: Karyawan / Absensi / Izin & Pengajuan / Gaji & Tunjangan / Kinerja / Kebijakan (`HR_GROUPS` in `App.jsx`). Each subsystem's screens, including its imports and settings, live in one section; the Kebijakan section holds the rules the other sections run on. The HR-only role gets these six as its whole navbar. The operational navbar has one HR dropdown with each group as a collapsible section (`{ section, links }` entries, rendered by `NavSection`), and the section holding the current page opens by default. `HRDashboard` uses the same six groups, so the vocabulary matches wherever you are.

### API Layer (`client/src/api.js`)
- Axios instance with `Authorization: Bearer <token>` header
- Base URL loaded from `/config.json` at runtime (allows VPS config without rebuild)
- Auto-refresh: on 401, queues in-flight requests, refreshes token, replays queue
- On refresh failure: clears localStorage, redirects to `/login`
- **The refresh token is an httpOnly cookie, never in JS.** Login and refresh set `refresh_token` (HttpOnly, SameSite=Strict, `Path=/api/auth`, Secure behind HTTPS via `X-Forwarded-Proto`); only the 8 h access token is in the body and localStorage. Every refresh rotates the cookie and fails closed if the old one cannot be blocklisted, and re-reads the user so a role change or deletion applies. Refresh tokens carry `typ: "refresh"` and `middleware.Authenticate` rejects them as Bearer credentials. Auth calls go through `authRequest` in `api.js` with `withCredentials` (the dev API is on another port); `/refresh` and `/logout` also refuse a cross-site `Origin` (`middleware.SameSiteOrigin`). Logout is a public route so it still revokes the cookie after the access token has expired
- `getAllEmployees()` pages through the roster: `GET /api/hr/employees` is paginated and **caps `limit` at 100**, so a single call silently truncates. Any picker that needs the whole roster must use it — a plain `getEmployees()` returns only the first 25 by default. Note the response is an envelope, `{data, page, limit, total}`, not a bare array
- **67+ exported functions** across 23+ domains (auth, users, items, inventory, warehouses, vendors, accounts, stock-history, stock-opname, invoices, transfers, branches, divisions, division-categories, dispatches, sales, pos-import, recipes, productions, invoice-templates, dispatch-templates, activity-log, stats, reports, account-adjustments, enumerations, hr-employees, hr-positions, hr-wages, hr-import, attendance, performance, leave, kasbon, payroll, payslip, hr-settings)

### Frontend Conventions
- All state is local `useState` — no Redux, Zustand, or Context API
- Data fetched per-component in `useEffect`
- All UI text in **Indonesian**
- Currency: `Intl.NumberFormat('id-ID', { style: 'currency', currency: 'IDR' })`
- `RequireAuth` HOC wraps all protected routes in `App.jsx`

---

## Database Schema

**PostgreSQL** with UUID primary keys (`gen_random_uuid()`), TIMESTAMPTZ (UTC), BigInt for currency (IDR cents).

### Tables

| Table | Purpose |
|---|---|
| `users` | Auth — username, password_hash, role (superuser\|admin\|manager\|staff\|hr\|store_manager\|branch_operator), branch_id (set **iff** role = branch_operator, table CHECK) |
| `token_blocklist` | Revoked JWT jti values with expiry |
| `accounts` | Chart of accounts — hierarchical (parent_id), types: asset/liability/equity/revenue/expense, system-protected |
| `warehouses` | Physical storage locations, linked to an inventory CoA account |
| `branches` | Business branches, each has revenue + expense + petty cash accounts; `attendance_mode` live/batch + `attendance_data_through` (migration 102) |
| `divisions` | Sub-units of a branch, each has revenue + expense + discount accounts |
| `division_categories` | POS revenue labels per division — matched by name against POS import lines to auto-fill revenue accounts. Despite the name, nothing to do with expense |
| `expense_categories` | Subaccount breakdown under a division's expense account — name + the child COA account it posts to |
| `vendors` | Supplier master |
| `vendor_bank_accounts` | Transfer destinations per vendor — bank_name, account_number, account_holder, bank_branch, is_primary, note. A vendor may hold any number; a partial unique index enforces at most one default. **Not** part of the chart of accounts: these are payment instructions, and a vendor's only accounting object remains its payable sub-account |
| `daily_purchases` | Pembelanjaan Harian header — branch, division, warehouse, expense_category, petty_cash_account_id (frozen), vendor, total_amount, status (posted/cancelled) |
| `daily_purchase_items` | Lines — item_id nullable (free-text lines are normal here), quantity, unit_index, price, conversion_factor |
| `petty_cash_counts` | One row per branch per date — opening/closing counts, the expected closing frozen at the moment of counting, variance and its mandatory note |
| `cash_deposits` | Setoran — branch cash → owner's bank, and petty cash top-ups. movement_type, from/to account, amount, reference, handed_to, status |
| `daily_purchase_templates` | Skeleton of a repeating shopping run — branch/division/warehouse/vendor defaults. **No quantities, no prices**, same rule as dispatch_templates |
| `daily_purchase_template_items` | Template lines — item (nullable, free-text allowed) + unit + sort order |
| `cash_day_counts` | Pelacakan Kas — the branch **till**, one row per branch per date. Opening/closing counts plus the frozen income and outgoing figures they were measured against |
| `inventory_lot_consumptions` | Which lot each deduction came out of — lot, quantity, FIFO value, source. Written by `service.FIFODeduct` |
| `pos_settlement_by_branch` | **View**, not a table. POS payment lines (`line_type = 'cash'`) resolved to a branch through the same recursive chart-of-accounts walk the branch P&L uses, split by payment method |
| `items` | Item master — name, code, units (JSONB array of {name, ratio}), is_stock, min_stock (low-stock threshold, in the base unit; 0 = unset) |
| `inventory` | Current stock lots per item+warehouse — quantity, unit_index, value (cents) |
| `stock_history` | Immutable movement log — type, quantity_change, value, source_id/type |
| `stock_transfers` | Warehouse-to-warehouse transfers with group_id for batch |
| `stock_opname` | Physical count header — warehouse, operator |
| `stock_opname_items` | Per-item count results — recorded vs actual, waste_value |
| `dispatches` | Warehouse-to-branch/division dispatch header |
| `dispatch_items` | Items in a dispatch |
| `invoices` | Purchase & expense invoices — payment_status, amount_paid, payment_date (latest settlement), photo_path |
| `invoice_items` | Line items on an invoice |
| `invoice_item_allocations` | Faktur distribusi split — per line, one row per destination (warehouse **xor** branch[+division]): quantity in the line's unit, frozen base_quantity, value share and debit_account_id |
| `invoice_templates` | Reusable invoice skeletons |
| `invoice_template_items` | Line items on a template |
| `dispatch_templates` | Reusable dispatch skeletons — default warehouse/branch/division/notes |
| `dispatch_template_items` | Items on a dispatch template (item + unit only; quantity is never stored) |
| `recipes` | Production recipes — output item, batch_size |
| `recipe_ingredients` | Ingredients per recipe |
| `productions` | Production batches — recipe, warehouse, batches run |
| `sales` | Manual sales records — account, amount, branch/division |
| `pos_imports` | POS Excel import header |
| `pos_import_lines` | Parsed lines per import — account, label, amount, line_type |
| `pos_import_batches` | One per uploaded POS file (migration 098): the parser's aggregates (`parsed`, server-written at parse) and what was confirmed + the commission inputs (`submitted`). The audit's two sides; `pos_imports.batch_id` links them. The Excel file itself is never stored |
| `account_adjustments` | Manual journal entries — account, amount, description |
| `enumerations` | Item breakdowns — source item → output item with value transfer |
| `activity_log` | Audit trail — user, action (CREATE/UPDATE/DELETE), entity_type, description |
| `daily_task_definitions` | Recurring back-office duties — task_type (purchasing/pos_import/manual), scope (global/per_branch), target_role, link_path, starts_on, due_offset_days, grace_days |
| `daily_task_completions` | Manual-type completions only; derived types are answered by the data |
| `staff_kpis` | Staff targets measured against a daily task — metric (completion_rate/same_day_rate/completed_count), target_value, weight |
| `hr_contract_templates` | Reusable PKWT/PKWTT condition presets — position, place of work, wage, job description, contract_months. Company-level fields are deliberately absent; they live in `hr_settings` |
| `employees` | HR employee master — code, name, position, branch, bank details, status, home `division_id`, `is_delivery_staff` |
| `shift_definitions` | Per-branch shift versions — code, name, one or two segments (start1/end1, optional start2/end2 for a split "jumping" shift), break_minutes, delivery_only, colour |
| `shift_assignments` | The **approved** roster — one shift per employee per day, optional division override (NULL = home division). No row = not rostered |
| `shift_change_requests` | A non-manager's change to *today's* roster, awaiting approval — pending/approved/rejected/superseded; at most one pending per cell |
| `positions` | Job positions catalog (Kasir, Koki, etc.) |
| `wage_components` | Catalog of wage component types (allowance/bonus/deduction/daily_allowance, fixed/variable), `grade_linked` (pays only the grade's %) |
| `performance_grades` | The one company-wide grade scale — label, min_score, pay_percent (migration 087) |
| `position_wage_templates` / `position_wage_template_components` | Per-position default base salary, working days and component amounts — prefill + bulk apply only |
| `employee_wage_structures` | Versioned wage structures per employee — base_salary, daily_rate, effective_date |
| `employee_wage_components` | Components attached to a wage structure version — amount |
| `attendance_records` | Daily attendance per employee — check_in/out times, source (manual/fingerprint/face), status, anomaly flags |
| `attendance_status_requests` | Ubah Status Kehadiran (migration 101) — a day's status set by hand: kind present/late/no_punch/absent/shift, manual check_in/out, optional `shift_id` (+ `prev_shift_id`), reason, pending/approved/rejected/cancelled. One pending per employee+day |
| `attendance_devices` | Registered fingerprint/face devices — device_key, name, active, last_seen_at |
| `work_schedules` | Weekly work schedule — day_of_week, start_time, end_time, late_grace_minutes |
| `public_holidays` | Public holiday dates — **pay only** (a weekday holiday worked doubles that day's uang makan). Not a day off: reconciliation treats it as a normal work day |
| `branch_closures` | Hari tutup cabang (migration 107) — one row per branch per day, `branch_id` NULL = every branch; date, reason, created_by. The only thing that excuses a day (see the rule below) |
| `performance_policies` | Rules that trigger violations — violation_type, threshold_minutes, deduction_points |
| `performance_violations` | Per-employee violations (auto from attendance or manual) |
| `performance_scores` | Monthly rolled-up score per employee (100 − deductions, or the override below) |
| `performance_score_overrides` | Superuser-set historical score per employee+month (migration 096) — `RecomputeScore` writes it instead of 100 − points |
| `leave_types` | Leave type catalog — name, is_paid |
| `leave_requests` | Employee leave requests — dates, day_count, status (pending/approved/rejected/cancelled) |
| `leave_balances` | **Legacy** annual quota (12/yr) — no longer read; superseded by the monthly allowance below |
| `leave_quota_usage` | One row per paid-leave day actually taken — date + cost (1 weekday, 2 Sat/Sun). Written on approval; a month's usage is a SUM, never a counter |
| `leave_monthly_quotas` | Per-employee, per-month override of the default allowance (4). No row = default |
| `kasbons` | Cash advance records — amount, installments, fund_source_account, status |
| `kasbon_installments` | Per-installment schedule for a kasbon (deducted on payroll close) |
| `payroll_periods` | Payroll period header — month, status (open/closed/paid) |
| `payroll_lines` | Per-employee line within a period — gross, deductions, net, reviewed flag, frozen `performance_grade` / `grade_pay_percent`, `probation_days` (days of the period paid daily instead) |
| `probation_daily_payments` | Daily cash pay of probation employees — employee, frozen branch, pay_date, amount, daily_rate, status (paid/cancelled), journal_entry_id |
| `benefit_claims`, `benefit_fund_movements` | **Archive only** (migration 094): the removed health-claim fund of 085. No code reads or writes them; an employee's leftover pension balance is `SUM(amount) WHERE fund = 'pension'`, cleared by hand by the accountant |
| `welfare_fund_movements` | Dana Kesejahteraan (retirement fund) ledger per employee: contribution (one per payroll period, unique), payout, opening. A balance is a SUM, never a counter
| `payroll_postings` | Queue/status of a closed period's automatic ledger posting — status, attempts, last_error, journal_entry_id |
| `operational_expense_amortizations` | Month-by-month schedule of an annual rent payment (`operational_expenses.billing = 'annual'`) — period_month, amount, frozen expense + prepaid accounts, status (scheduled/posted/cancelled), journal_entry_id |
| `policies` | Policy registry (migration 097): one row per policy defined in `internal/policy/catalog` — enabled, `params` JSONB overrides, version. Rows are created by `policy.Sync` on server start |
| `policy_rules` | One row per condition of a policy — `mode` enforce / warn / off |
| `hr_settings` | Company-level HR config (singleton, id=1) — company_name, address, logo_path, payslip footer, absence grace days, **plus the document-generation defaults**: company_phone/email/city, signatory_name/position/national_id, doc_number_format + doc_number_counter, doc_working_hours, doc_payment_info, doc_probation_months |
| `employee_documents` | Signed scans/files filed per employee (onboarding uploads + kept letters) — doc_type, title, file_path, is_signed, uploaded_by. Files live in the uploads dir; served through an authenticated download endpoint, not `/uploads/` |

### Key DB Rules
- Hard deletes only (no soft delete)
- `accounts.balance` updated in real time on every financial transaction
- Accounts payable is split per vendor: each vendor owns a sub-account `Utang Usaha - <name>` (numbers 20101+) under the system parent `Utang Usaha` (20100), linked via `vendors.account_id`. Invoices with no vendor post to `Utang Usaha - Lainnya` (20999). The 20100 parent holds no balance of its own. Resolve the account with `service.VendorPayableAccountID()`, never by looking up 20100 directly
- `items.units` runs **largest → smallest**, so the base unit is the **last** entry (`unit_index = len-1`), not index 0. `perPrev` on entry i says how many of unit i fit in one unit i-1
- Inventory is stored at the base unit, and **nothing in the deduction path converts units** — `service.FIFODeduct` compares the requested quantity directly against `inventory.quantity`. Every lot of an item must therefore share one `unit_index`. Changing an item's units rescales its lots in the same transaction (`handler.rescaleInventoryForUnits`); dropping a unit that stock is held in is rejected outright. `items.min_stock` is denominated in the same base unit and is rescaled by the same factor on a units edit — a threshold left unconverted would silently change what it means. The item list compares it against the summed on-hand quantity to flag low stock
- Purchase invoice lines and dispatch lines are **entered in any unit and converted to the base unit** before touching inventory. The rate is `handler.resolveLineConversion()`: the item's own `perPrev` chain, unless the line carries a one-off `conversion_factor` override (a supplier's dus holding 20 where the catalogue says 24). The override is stored on `invoice_items.conversion_factor` / `dispatch_items.conversion_factor` — **never** written back to `items.units` — and every reversal (invoice edit/delete, dispatch edit/cancel) must unwind at the *stored* factor, not today's catalogue figure. `stock_history` for these paths records base-unit quantities
- A parent account's reported total is **its own balance plus its children's**, not the children alone (`totalOf` in Accounts.jsx, `effectiveBalance` in FinancialReport.jsx). Pure grouping accounts carry zero so they are unaffected, but a division expense account holds both: dispatch usage debits the parent directly, purchases debit its expense-category children. Summing only children silently drops the dispatch spending
- Operational expense is split by `expense_categories`: each row is a named child account under a division's `expense_account_id`, created together with its account in one transaction (`handler/expense_categories.go`). An expense invoice's `expense_category_id` routes the debit there; blank posts to the division parent as before. `invoiceExpenseAccountID` resolves category → division → branch, and edit/delete reversals must pass the **stored** category so the credit lands on the account that was debited. A category whose account has journal lines cannot be deleted
- A branch's slice of the P&L is a question about the **chart of accounts**, not about the journal: `journal_lines` has no branch dimension and does not need one, because every revenue/expense account is branch-scoped by construction. `handler.accountBranchOwnerSQL` resolves it — a branch owns its own revenue/expense accounts, a division's revenue/expense/discount accounts belong to `divisions.branch_id`, and everything hung *underneath* those inherits the owner via a recursive descent (that is how expense categories and `Beban Gaji - <cabang>` land on the right branch without their own link). Accounts no branch owns (e.g. `Pendapatan Ongkir DO` 49900) go to a separate **Umum** column — never spread across branches, so a branch's profit only carries costs it actually owns. **Both** `GET /api/reports/profit-loss-by-branch` and the org-wide `GET /api/reports/financial` take their period amounts from the journal, through the one shared `handler.plActivityByAccount` — so the branch columns sum to the combined figure by construction, and ticking "Rincian per cabang" re-slices the same money instead of re-deriving it. `financial` used to sum the source tables (sales, pos_import_lines, invoices, account_adjustments) for its period figures, and the two disagreed on the same period: that path misses everything reaching a P&L account without passing through those tables (payroll, Pembelanjaan Harian, opname write-offs), values dispatch consumption at the mirror invoice's booked price rather than FIFO cost, and never filtered cancelled invoices out of its expense total. **Do not reintroduce a second definition of period P&L activity** — `handler.TestFinancialAgreesWithBranchSplit` fails per-account if either report grows its own. Note this is only about the *income statement*: `financial`'s balance-sheet figures are still `accounts.balance` (correct — nothing writes it outside `service.Post`), and `total_adjustments` is still an informational column read from `account_adjustments`
- The **periodic** P&L (`GET /api/reports/profit-loss-periodic`, page `/reports/profit-loss`) is that same money bucketed into columns, and it composes the shared `handler.plAmountSQL` / `plActivityFromSQL` fragments rather than writing its own aggregate — the third spelling of "what a P&L account did" would have been undetectable from any single report's totals, since each still adds up internally while disagreeing with the others. `handler.TestPeriodicBucketsSumToPeriodTotal` asserts per account that the buckets sum to the unbucketed figure over the same range. Columns are bounded on purpose: 6 months, year-to-date, or 2-5 whole years (`maxPeriodColumns` = 12)
- **Divisions are compared across branches by name.** Each branch owns its own `divisions` rows, so "Dapur" is several ids sharing a name, and the periodic report's `division` parameter takes the *name*. `handler.accountDivisionOwnerSQL` is the division-level twin of `accountBranchOwnerSQL` — same recursive descent from a division's revenue/expense/discount accounts, so expense categories inherit their division. A branch with no division of that name produces **no group at all** and is listed in `excluded_branches`: a column of zeros for a division that does not exist reads exactly like a bad month. Note a branch's *own* accounts belong to no division and correctly drop out of a division-filtered view, and no **Umum** group can appear there either
- Every dispatch auto-creates a mirror **expense invoice** (`handler.CreateDispatch`, `invoices.dispatch_id` set, `payment_status = 'dispatched'`) — that invoice *is* how the consumption reaches the division's expense account, and it carries the same items as the dispatch's `stock_history` rows. So the dispatch is visible twice in the source tables at slightly different values (invoice at booked price, `stock_history` at FIFO cost). **Any aggregate must pick exactly one side.** Reading `stock_history WHERE source_type = 'dispatch'` and `invoices WHERE invoice_type = 'expense'` in the same total doubles every dispatch — that was the dashboard chart's bug (`handler.StockFlow`), which reported ~2× spend on every day. Aggregates that read invoices *only* (financial report, expense summary, expense report) are correct as they stand and must keep including dispatch invoices, since that is where dispatch consumption enters. Cash reports are the exception: `handler.CashSummary` filters `dispatch_id IS NULL`, because the cash for those goods already left as a purchase invoice. The journal is safe by construction — the dispatch posts one `service.Post` entry and the auto-invoice posts none. Per-item views of *purchase* history are the other side of the same coin: an `invoice_items` row on a dispatch's mirror invoice is stock leaving at cost, not a purchase, so `GetItemLastPrice`, `GetItemPurchaseHistory` and the three `GetItemPrice*` rollups all filter `dispatch_id IS NULL` — without it the item page lists dispatches as purchases (badged with the raw sentinel "dispatched") and the price min/max/last mixes booked cost into supplier prices. Dispatch lines are reported separately by `GetItemDispatchHistory`
- **A payment is dated when the cash moved, not when it was keyed in.** `POST /api/invoices/:id/pay` takes an optional `payment_date` (defaulting to today, future dates refused) and that date becomes the settlement entry's journal date — an invoice paid on Friday and recorded on Monday lands in Friday's books. `invoices.payment_date` caches the *latest* settlement so the list and detail can show it without a join; the per-payment history stays where it already was, one `journal_entries` row per payment (`source_type = 'invoice_payment'`), which is what a partial invoice's earlier instalments are read from. Creating an invoice already marked paid/partial also accepts `payment_date`, defaulting to the invoice date — its pre-existing meaning
- **A faktur distribusi is a purchase invoice with `is_distributed = true` and no header warehouse/branch/division.** Each line's quantity is split across `invoice_item_allocations` (any ratio, must sum to the line). A warehouse allocation behaves like a normal purchase into that warehouse (lot, `stock_history`, `Dr Persediaan`); a branch/division allocation is consumed on arrival and debits `invoiceExpenseAccountID(nil, division, branch)` — the account a dispatch there would hit — with no stock movement. One journal entry: one Dr per destination account, Cr the vendor payable. Each line's value is split proportionally with the rounding remainder on the last allocation, so the entry balances to the rupiah. The allocation's value, base quantity and debit account are **frozen on the row** and every reversal (edit, delete) unwinds from them. Edits follow the normal invoice rule: price-only (same item × destination × base qty, same date) revalues via `repriceReceivedStock`, anything else reverses and reposts. Whether an invoice is distributed is fixed at creation. Like Pembelanjaan Harian, the branch shares are visible to the journal-based P&L but **not** to the invoice-based Expense Summary / Expense Report, which read `invoice_type = 'expense'`. Code: `handler/invoice_distribution.go`; UI: `components/InvoiceDistribution.jsx` (the last destination row of a line auto-shows the unallocated remainder until typed into)
- **A POS import is audited against the file it came from** (migration 098, `service/pos_import_audit.go`). Every amount on the import screen is editable and the platform commission is driven by a hand-typed "received" figure, so `POST /parse` stores the parser's aggregates in `pos_import_batches` and returns `batch_id`; `POST /confirm` names it (409 if already confirmed — one parse, one confirm) and records the summed confirmed lines plus the applied commission rows. `ComparePOSImport` derives, per line, file → expected (file less the commission share) → saved; only saved ≠ expected is a manual edit. **"Expected" mirrors `handleApplyCommission` in `SalesImport.jsx` step for step, JS `Math.round` included** — change one and you must change the other, or every untouched import reports edits (`TestPOSAudit_*`). The original side is never taken from the client. The batch keeps its own copy of what was confirmed, so the audit survives the import being deleted. Unconfirmed batches are swept after 7 days. **The audit never blocks a save**: a missing, unknown or unreadable `batch_id` (a page loaded before a deploy, a swept batch) imports without an audit and with `pos_imports.batch_id` NULL, and commission rows the audit cannot use are dropped rather than refused — only the journal-building mappings are validated
- FIFO lot consumption: always deduct from oldest `inventory` rows first
- Every movement of stock leaves a `stock_history` row, including manual lot create/edit/delete — the item history reconstructs on-hand from these, so a change without one makes the quantity disagree with the sum of its own history. Manual lots use type `manual_in` / `manual_out` (never `purchase`: there is no invoice, vendor or price behind them, and the item detail page groups its flow breakdown by this label) with `source_type = 'inventory'`. Use `handler.recordManualStockMove`
- Every branch owns a **"Kas Kecil - &lt;Cabang&gt;"** asset account, numbered 11100-11199 under the system parent `Kas dan Setara Kas` (11000), created together with the branch in `handler.createBranchPettyCashAccount` and backfilled for existing branches by migration 062. The range is not arbitrary: `GetNextInventoryAccountNumber` allocates warehouse inventory accounts as `MAX(account_number) + 1` over the whole 11000-19999 span and those already sit at 12001+, so petty cash must stay *below* that maximum or every future warehouse account silently jumps range. `branches.petty_cash_account_id` is the link; deleting a branch whose box is non-zero is refused rather than stranding the money in an unlinked account
- **Pembelanjaan Harian is its own table, not an invoice with a flag.** It is a purchase mechanically — FIFO lots, `stock_history`, unit conversion, expense-category routing all behave exactly as on an invoice — but settlement differs: cash changes hands at the stall, so there is no payable, no due date, no payment status, and it must never touch `Utang Usaha`. One entry does the lot: `Dr Persediaan - <Gudang>` (stock lines) + `Dr Beban - <Divisi>/<Kategori>` (non-stock lines) `Cr Kas Kecil - <Cabang>`. The credit is what makes the day's count checkable. **The cost of the separate table is that invoice-derived aggregates do not see these rows**: `GetItemPurchaseHistory`, `GetItemLastPrice`, the price-history rollups, the financial report's period figures and the expense report all read `invoice_items` / `invoices` and therefore exclude daily purchases. Stock quantities and the journal *are* correct, because both go through the shared services. Any new aggregate that means "everything we bought" must union both sources — and, per the dispatch rule above, must still pick exactly one side per source
- The petty cash account credited is **frozen onto `daily_purchases.petty_cash_account_id`**, not looked up from the branch at read time. Repointing a branch at a new box must not rewrite where last month's money came from. The same applies to `daily_purchase_items.conversion_factor`: a cancellation unwinds at the factor that was booked, never today's catalogue figure
- Recording a spend is **never blocked for want of a recorded top-up**. The money left the box whether or not Setoran knows about it, so refusing would make the spend invisible — strictly worse than a negative `Kas Kecil` balance, which is itself the signal that a top-up is missing. The create response carries the resulting balance so the UI can say so. Setoran is the opposite case and *does* check the source balance: it is recorded by the person moving the money, so getting it right at entry is both possible and cheaper
- **A petty cash count never posts to the ledger.** It is an observation of a physical box; letting a typo write a journal entry would mean a miscount could rewrite the books. `expected_closing` and `variance` are computed at the moment the closing is recorded and frozen onto the row — recomputing them on read would let a spend backdated into a closed day quietly change a variance someone has already signed off on. The board shows both the frozen pair and a live recomputation, and the difference between them is worth seeing. A non-zero variance cannot be saved without a note (enforced by a table CHECK, not just the handler). Re-recording an opening clears that day's closing, because a variance measured against the old opening is now meaningless
- **Kas Kecil and Pelacakan Kas are two different piles of money**, which is why they are two pages and two tables. `Kas Kecil` is a float the branch *buys* from — filled by top-up, emptied by Pembelanjaan Harian, nothing is ever sold out of it. The *till* (`cash_day_counts`) is filled by customers paying cash and emptied by setoran and by invoices settled in notes. Merging them would let a shortfall in one be covered by a surplus in the other, which is precisely the error the counts exist to catch. So `SumCashInvoicesForBranchDay` must never include Pembelanjaan Harian, and the petty cash day must never include POS takings
- Which accounts count as physical cash is `accounts.is_cash_drawer`, **not** a hard-coded account number. A POS import settles into one account per payment method (Cash, EDC BCA, TRANSFER BCA, GoFood, ShopeeFood); only the flagged ones are reconciled against a drawer count, and the rest are reported so the day's takings can be checked against what the EDC and the platforms actually settled. A second till needs a checkbox, not a deploy
- `pos_imports` carries no branch column, so `pos_settlement_by_branch` resolves one by walking down the chart of accounts from each branch's own accounts — the same recursive descent as `handler.accountBranchOwnerSQL` and `service.posImportDoneByBranch`. It has to be done from the **revenue** lines: a payment line posts to a shared account ("Cash" 11001) that no branch owns, so attributing it directly would put every branch's cash in one bucket
- Cash paid out of a drawer is matched on `COALESCE(invoices.payment_date, invoices.date)`, not the invoice date. The till was emptied on the day the notes changed hands; an invoice dated last Friday and settled today belongs to today's count
- **A depleted inventory lot is kept, not deleted.** `service.FIFODeduct` stamps `inventory.depleted_at` and zeroes the row, and writes one `inventory_lot_consumptions` row per lot it took from. Deleting the lot used to destroy the only evidence the delivery ever existed, which is why per-lot history was impossible. `GetInventoryLotsForFIFO` filters `quantity > 0`, so the surviving rows are invisible to FIFO itself. `LotSource` is passed **variadically** so the fourteen pre-existing call sites still compile and the paths with no meaningful user (an invoice being edited, a purchase being cancelled) can omit it — the consumption row is still written either way, so a lot's arithmetic always closes. Lots consumed before migration 068 cannot be reconstructed and the lot page says so rather than showing an empty list
- The inventory list shows **zero-stock rows by default** (`include_empty`, default on): depleted lots, and stocked items with no lot at all, which carry a NULL lot id and support no actions. Ordering is server-side through a closed `sort`/`dir` CASE ladder because the list is paginated — sorting one page of 25 sorts nothing
- The `petty_cash` daily task is satisfied only when **both** ends are counted — an opening with no closing is precisely the omission the duty exists to catch — and is attributed to whoever recorded the closing, since that is the person who owns the variance
- Nothing writes `accounts.balance` outside `service.Post`, which refuses an unbalanced entry and routes unresolvable legs to the suspense account. `GET /api/accounts/trial-balance` reports per-account drift between the cached balance and the journal — a healthy system returns an empty list
- `go test ./...` runs the handler tests against the **real** database, so fixtures leave rows in the live Chart of Accounts. A fixture's own `t.Cleanup` cannot delete an account once a journal entry references it (FK, and the error is swallowed), which is how hundreds of fake accounts carrying real balances once accumulated. `handler.TestMain` sweeps them after each run: it deletes fixture-shaped rows (8-hex suffix; accounts additionally must have no COA number, no parent and no `is_system`), removes the journal entries touching them, rolls back the balance those entries gave any surviving shared account, and only commits when the equation and per-account drift are both still 0. Name new fixture accounts `<Prefix> <8 hex>` so the sweep can find them
- Stock opname corrections are append-only: a correction is a new `stock_opname_items` row with `is_correction = true`, never an edit of the original. An item counted down to 0 loses its inventory lots and disappears from the warehouse, so the correction UI lists the union of current lots **and** the opname's own items (the zeroed ones at system qty 0) — otherwise the rows most likely to need fixing are the ones you cannot reach. A correction that puts stock back is valued at the cost this opname wrote off (`handler.opnameNetWaste`), not at the latest purchase price, and carries a **negative** `waste_value` so the opname's net loss drops by what was restored. That is what keeps the write-off and its reversal from leaving a residue in `Selisih Persediaan`, and what stops a second correction reversing the same value twice. Only quantity beyond what the opname removed is a genuine surplus, priced from the last purchase
- Currency: BigInt cents throughout; never use NUMERIC/FLOAT for money
- **Payroll rules (Dec 2026, migration 103, `service/payroll_rules.go`).** A full month pays the base salary whatever the period length; every day added or cut (unpaid leave, uncovered Alpha, overtime days, late/early minutes, unused allowance days) is priced at **base ÷ 26** (`service.StandardWorkingDays`, `DailyRateFromBase`). `working_days_per_month` is always 26 — the wage/template/import paths force it and the UI shows it read-only; payroll generation derives the daily rate from the base salary, never from the stored figure. Uang makan (`daily_allowance` + the holiday extra) never enters gross/net, the bank Excel or the payslip totals; the payslip lists it in its own information block under the net pay. **Every cut can be overridden in the payroll review panel** (`ReviewDrawer` → `DeductionsPanel`: total shown, breakdown behind a toggle): `PUT/DELETE /api/hr/payroll/lines/{id}/adjustments/{kind}` (`kasbon` / `unpaid_leave` / `half_day` / `attendance_cut`, `{amount, note}`, note required) writes `payroll_line_adjustments` (calculated vs amount in force) and puts the amount on the line column; "Perbarui Potongan" refreshes only the calculated figure and keeps the override; regenerating a line drops its overrides. A kasbon override may not exceed what is still owed. At close `service.SettleKasbonForLine` splits the line's kasbon cut over the installments: a due installment cut short keeps the cut part (deducted) and **the rest is added to next month's installment**; a larger cut repays future installments early
- **A disbursed kasbon can be edited or cancelled, by a manager or superuser only** (`service/kasbon_manage.go`, `handler/kasbon_manage.go`, `KasbonManageModal.jsx` on the kasbon detail page). The ordinary `PUT /:id` / `POST /:id/cancel` still stop at pending (edit) / approved (cancel). `PUT /:id/manage` on a processed kasbon keeps every deducted installment as history: the new amount must be ≥ what was repaid, the body's installments are the new schedule of the rest (current month → +12, never a month already deducted), and a change of amount or fund source posts **one** correcting entry (`CorrectionLines`: Dr old fund old amount, Cr new fund new amount, Piutang Karyawan the difference); nothing left → resolved. `POST /:id/void` on a processed kasbon returns what is still owed to the fund source (Dr fund / Cr Piutang Karyawan), deletes the pending installments and marks it cancelled; deducted installments stay repaid. Both re-derive the kasbon cut of the employee's open payroll lines (`ResyncKasbonOnOpenLines`; a reviewer override stays, capped at what is still owed)
- **Generated payroll lines are frozen; "Perbarui Potongan" catches them up** (`POST /api/hr/payroll/periods/{id}/refresh-deductions`, button on the period page, `service.RefreshPeriodDeductions`). Corrections made on other pages after generation (a pardoned early leave, Alpa → Libur, a cancelled leave, a backdated permit) change attendance but not the line. The refresh re-derives every open line's leave / Alpha / half-day / late-early deductions with the same functions as generation (`DeriveLineDeductions`), re-resolves each line's score and grade (a moved tier re-prices that line's grade-linked components from its wage structure; Service Charge shares are always re-resolved; totals move by the change, so other component amounts stay as reviewed), syncs overtime hours to the approved requests (keeping the reviewer's correction), keeps the reviewer's other inputs (overtime days, holiday days, components the grade does not touch, kasbon, frozen rates) and recomputes the derived amounts through `CalcLine` with the current multipliers, as `ReviewLine` does. A reviewed line whose net pay moves is unreviewed. A new wage structure still needs a per-line regenerate. Wherever this file says "regenerate open periods" for attendance/leave changes, the refresh is the bulk way to do it
- Closing a payroll period does NOT write the ledger inline: it queues a `payroll_postings` row in the same transaction, and `service.PayrollPoster` writes one balanced journal entry per period in the background (`Beban Gaji - <cabang>` debited net + kasbon per branch, Kas credited net, Piutang Karyawan credited the kasbon repayments). The queue row is the durability guarantee — a restart mid-post is retried by the startup/5-min sweep, capped at `MaxPostingAttempts`. Never post payroll to the ledger from the frontend, and never re-add a manual "process to accounting" step
- **Sewa can be paid a year up front, and is then an asset, not a month's expense.** An operational expense with `billing = 'annual'` (Sewa only; `due_date` required and is the first day of the lease year, `period_month` is its month) debits the branch's **"Sewa Dibayar di Muka - &lt;Cabang&gt;"** (10501-10599 under the system parent 10500, created on the branch's first annual rent by `handler.ensurePrepaidRentAccount`, linked via `branches.prepaid_rent_account_id`). Kept **outside 11000-19999** for the same reason petty cash sits below the inventory accounts: `GetNextInventoryAccountNumber` is MAX + 1 over that span. The payment writes twelve `operational_expense_amortizations` rows (`service.AmortizationSchedule`: equal twelfths, remainder on the last), and each becomes `Dr <category account> Cr Sewa Dibayar di Muka` **only once its month has started** — posting all twelve on the day of payment would date entries in the future, and `accounts.balance` moves on post, so the balance sheet would show next year's rent as used. Months already started are caught up inside the create transaction; the rest are posted by `service.AmortizationPoster` (startup + hourly, capped at `MaxAmortizationAttempts`). An entry is dated the first of its month, or the payment date if that is later — catch-up never reaches back into a month already reported on. Amortization entries use `source_type = 'operational_expense'` with the **payment's** id, so per-branch ledger attribution works unchanged. Cancelling reverses in one entry: Dr the payment source, Cr prepaid for what is still prepaid, Cr the expense for the months already posted; scheduled months become `cancelled` and never post. The Statistik page (`/api/reports/operational-expenses`) reads annual rent **through the schedule**, one twelfth per month, never as one row on its due month. **Editing** (`PUT /api/operational-expenses/{id}`, admin): a monthly row whose amount, payment date, category or paying account changes is reversed on its old date and reposted on the new one (same as an invoice revision); reference/notes/billed month/due date alone touch no journal line. An annual row takes reference and notes only — its money is changed by cancelling and re-recording
- **Employees work seven days a week; days off are paid leave from a monthly allowance.** Every work schedule is `{1..7}` (migration 077, and `DefaultSchedule`). Each `uses_quota` leave type draws on **4 days per allowance period** (`service.DefaultMonthlyLeaveQuota`). A period is the **payroll period, not the calendar month**: with the policy cut-off C (default 25) the period labelled M runs C+1 of M-1 → C of M (`service.LeavePeriodOf` / `LeavePeriodRange`; cut-off 0 = calendar month), and Alpha allocation, balances, approval checks and the UI previews (`periodOf` in `leaveRules.js`) all group by it. `leave_monthly_quotas.month` is the period label, and a Saturday or Sunday off costs **2** (`service.LeaveDayCost`) because those are the outlets' busiest days — so one weekend fills a month. Days the employee's branch is closed (`branch_closures`) and days the employee checked in cost nothing; a public holiday costs like any other day. A leave spanning the cut-off draws on both periods (`QuotaCostByMonth`), and approval refuses it if *either* month would overdraw (`QuotaExceededError` names the month). Usage lives in `leave_quota_usage`, written by `service.ApproveLeave`. **A `uses_quota` request (cuti) needs no approval**: `CreateLeaveRequest` runs `ApproveLeave` in the same transaction it inserts the request, so it is saved `approved`, or refused with 409 `quota_exceeded` (nothing saved) when the allowance is short. **HR may save it over the allowance** (a field correction): the 409 carries `can_override` + `shortfalls`, and a retry with `confirm_over_quota: true` (create, single approve, Koreksi Alpa → Libur) plus a reason/note runs `service.ApproveLeaveWith(…, ApproveOptions{AllowOverQuota})`, which saves it, reports `over_quota` and logs "MELEBIHI JATAH" — unless a short period's payroll is not `open` (`PayrollClosedForPeriod`), then never. Bulk approvals never override. Balances show `unused_days` 0 and `overdrawn_days`; evaluation settles the rest (attendance days, no unused allowance to pay out). UI: `askOverQuota` / `approveLeave` in `leaveRules.js`. Only other types (Sakit, Izin, …) stay `pending` for a manager. Cancelling releases the leave **from a chosen day on** (`cancel_from` on `POST /api/hr/leave-requests/:id/cancel`, `service.CancelApprovedLeave`): the allowance is refunded (`leave_quota_usage` rows from that day deleted) and the attendance rows stop being `leave` — each day is rebuilt from its punches (`RecomputeDay`: punch → present, none on a past day → absent, i.e. Alpha). The default (`DefaultCancelFrom`) is today, **including today**, for leave in progress, and the start for leave not begun or already over. A day before today is a **backdated cancellation** (records are often keyed in late): it needs `confirm_backdated: true` (409 `backdated_requires_confirmation` otherwise) and is logged "MUNDUR TANGGAL". Releasing from the first day cancels the request; from a later day it is **shortened** instead (`end_date` = day before, `day_count` recomputed, stays approved), so the days already taken keep blocking overlaps. Payroll lines already generated for released days keep their frozen figures — regenerate open periods. **Unused days do not carry over — payroll pays them out** at base ÷ 26 per day (`service.UnusedLeavePay`, `payroll_lines.unused_leave_days` / `unused_leave_amount`, part of gross; only for employees in payroll the whole period — not if they joined during it or had probation days in it). The indicator stays (Libur → "Sisa Jatah Libur", employee Libur tab, `GET /api/hr/leave-balances?month=`)
- **Alpha (absent without permission) draws on the same monthly allowance, then on pay** (`service/alpha.go`, migration 089). An Alpha day is an `attendance_records` row left `absent`. It costs what a day off costs (`LeaveDayCost`: 1, or 2 on Sat/Sun) and is paid from what the month's allowance has left after approved leave, in date order. A day the remainder cannot cover **in full** is unpaid — cut at cost × daily rate, so a weekend is 2× like unpaid weekend leave — and the partial allowance it could not use is kept for a later day. Nothing is stored: it is derived from attendance + `leave_quota_usage` on every read, so a correction, a backdated leave or a cancellation changes it by itself. Leave approval counts the allowance Alpha already used (excluding the request's own days, which stop being Alpha), so leave can never push a paid-for Alpha day into unpaid. Every balance (`MonthlyLeaveBalance.WithAlpha`) shows the split. On payroll the cut is **folded into `unpaid_leave_days` / `unpaid_leave_deduction`** so every net-pay formula and total stays correct, and `payroll_lines.alpha_unpaid_days` / `alpha_deduction` record the Alpha share for the payslip and period page — keep both paths (`service.GenerateLines` and the single-line regenerate in `handler/payroll.go`) in step. The `absent_no_leave` performance violation is unchanged and applies on top
- **Leave planning cannot be backdated quietly.** `POST /api/hr/leave-requests` with a start date before today (server's business date, `handler.today()`) returns 409 `backdated_requires_confirmation` unless the body carries `confirm_backdated: true`. The request is then frozen as `leave_requests.is_backdated`, badged "MUNDUR TANGGAL", and must be approved **individually** by a manager/owner — the leave page's `bulk-approve` refuses it (cuti is the exception: it is auto-approved like any other cuti, keeping the flag). The one sanctioned bulk path is the queue-wide approval below, and only when the manager ticks "include backdated" — the flag is kept and the log says so. The flag is set from the server's date, never trusted from the client. All three create forms (Cuti, Pengajuan, Perencanaan Tenaga Kerja) go through `pages/hr/leaveRules.js` `submitLeaveRequest`, which shows the warning prompt
- **Queue-wide bulk approval (Persetujuan → "Setujui Semua…", `handler/approvals_bulk.go`)** covers leave, overtime, shift changes and attendance permits under the page filters. `POST /api/hr/approvals/bulk-preview` runs every approval in **one** transaction with a savepoint per item and always rolls back, so later items see the allowance earlier ones used and the preview predicts the real run exactly; `POST /api/hr/approvals/bulk-approve` then takes those `{type, id}` items (≤ 100 per call, the client sends 50) and approves each in **its own** transaction, in the order given, re-reading pending state and `is_backdated` from the database. Both go through the same per-type code as the single buttons (`LeaveHandler.approveInTx`, `decidePermissionInTx`, `ShiftHandler.decideShiftChangeInTx` + `approveShiftChangeFn`, `ApproveOvertimeRequest`) — add a rule to an approval there, never to the bulk handler. Every bulk decision is logged with "— persetujuan massal". Kasbon is deliberately not included (disbursement is a separate flow)
- **Shifts are rostered from manpower planning under a date rule the server enforces** (`handler/shifts.go`): a day before today is read-only for everyone; today's roster changes only with a manager's approval — anyone else's edit becomes a `shift_change_requests` row and the approved roster stays in force until it is decided (a manager's own edit applies directly and supersedes any open request); future days apply directly. A request whose day has passed can only be rejected. Each branch owns its own shift definitions; a shift must belong to the employee's branch, a `delivery_only` shift needs `employees.is_delivery_staff` (un-flagging someone still rostered on one from today on is refused), and an approved-leave day cannot be rostered. Coverage is judged per **division**: a day counts towards the assignment's division override, else the employee's home division. **Division and position are separate axes**: `position_id` (jabatan) drives the wage structure, `employees.division_id` (divisi) drives manpower planning. The home division is edited on the employee form (`division_id` on `POST/PUT /api/hr/employees`, omitted = unchanged, so onboarding and HR import never clear it) as well as by the shift-profile endpoint; both refuse a division of another branch, and `UpdateEmployee` itself drops the division when the branch changes. Attendance uses the approved shift: `service.ScheduleWithShift` replaces the branch schedule's start/end for that employee and day (a split shift is judged first-segment start → last-segment end, since attendance has one check-in/out per day); with no assignment the day is **not judged late or early at all** (`Schedule.NoShift`) — lateness is measured against the shift, never the branch's opening time — and the attendance list returns `no_shift` so the pages show "Tanpa Shift" (and `anomaly_only` includes it); the branch hours still place punches on a work day and decide when the day is over. Changing **today's** roster (applied directly or approved) re-judges today's attendance at once via `service.RecomputeDay`, so a shift assigned after check-in counts. Payroll's hourly rate still comes from the branch schedule. A shift that was ever rostered is deactivated, not deleted
- **Ganti shift (served a different shift) is an attendance correction, not a roster change** (migration 095, `handler/attendance_served_shift.go`). When an employee worked another shift than rostered, agreed verbally with the manager, Koreksi Kehadiran stores it on `attendance_records.served_shift_id` (`POST/DELETE /api/hr/attendance/:id/served-shift`, `GET …/shift-options`; shift must be an active one of the employee's branch, DO-only needs DO staff, not the rostered one; present/absent days only). `GetShiftHoursForEmployeeDate` prefers it over `shift_assignments`, so every recompute judges the day against the served shift, and `service.ExcuseServedShift` (run last in `ComputeDay`) records the day as fine: present, no late/early/missing-punch/half-day flag → no attendance cut, no violation. The approved roster is untouched. Joins that show "the day's shift" (history, roster, payroll cut) use `COALESCE(ar.served_shift_id, sa.shift_id)`; a shift referenced by a served day is deactivated, not deleted
- **Leave changed after the fact is corrected from Koreksi Kehadiran, always through a leave request** (`handler/attendance_leave_correction.go`, `service.ReleaseLeaveDay`). Plans change after manpower planning, and a bare `attendance_records.status` flip would leave the allowance and manpower planning (which reads `leave_requests`) telling the old story, so `PUT /api/hr/attendance/:id` **refuses** any status change into or out of `leave`. **Alpa → Libur** (`POST /api/hr/attendance/:id/to-leave {leave_type_id, note, has_doctor_note?}`; absent, unpunched, no served shift): a one-day leave request (`is_backdated` from the server date, reason "Koreksi kehadiran: …") run through `ApproveLeave` — cuti for anyone (409 when the allowance is short, nothing saved), other types only when the caller holds `RoleManager`, else it stays pending and the day stays Alpa. **Libur → Masuk kerja** (`POST …/:id/release-leave {note}`): exactly that one day is given back — its allowance refunded, attendance rebuilt by `RecomputeDay` (punch → present, none on a past day → Alpa) — and the request keeps the days on both sides: single day → cancelled, an edge → `ResizeLeaveRequest`, a middle day → **split**: the original ends the day before and a new approved request (same type, reason, doctor note, backdated flag, decision) takes the days after, with their `leave_quota_usage` rows **moved** to it (`MoveLeaveQuotaUsageAfter`), never re-charged or re-approved. A `leave` day with no approved request behind it (old raw edits) is just rebuilt. `GET …/:id/leave` feeds both dialogs (covering request, `has_punch`, `can_approve`). Both are logged; past dates are tagged "MUNDUR TANGGAL". **Tukar Libur** (migration 100): when `ApproveLeaveWith` writes leave onto a day before the approval date (WIB) it sets `attendance_records.is_leave_swap` (not for `ApproveOptions.Historical`, the superuser backfill); `ReleaseLeaveAttendance` clears it, a split leaves it. It is still `leave` for every rule — only the attendance lists show it apart (`StatusChip swap`, grid "TL", `pages/hr/attendanceStatus.js`). Generated payroll lines keep their frozen figures — regenerate open periods
- **Two correction screens, split by whether the day has data** (migration 101, `service/attendance_status_change.go`, `handler/attendance_status_requests.go`). **Koreksi Kehadiran** is for days that carry data but are wrong (half day, ganti shift, leave changed after the fact). Days with **no data** (Alpa, nothing punched, a shift never rostered) are fixed from the attendance dashboard: every card and roster row has **Riwayat** → `AttendanceStatusDialog.jsx` (30 days, pageable; `GET /api/hr/attendance/employees/:id/history?to=` — or `?from=&to=`, ≤ 62 days, which the employee page's **Absensi** tab uses to list every day of the month with the same Ubah action via the exported `ChangeStatusForm`; same `GetAttendanceHistory` builder plus `editable`/`locked_reason`/`pending_request` per day and the branch's assignable `shifts`), where a day becomes Hadir / Terlambat (manual times, source `manual`; lateness is still derived from the shift) / Hadir Tanpa Absen / Alpa (both slots manual-NULL, so a rebuild cannot bring punches back) / Atur Shift (roster cell only) / Libur (the existing `to-leave` flow, `ToLeaveDialog.jsx`). Any change may also set the day's shift — a past roster is otherwise read-only and a day without a shift is never judged late — written to `shift_assignments` (division kept, roster rules of `ValidateStatusChangeShift`), retiring open `shift_change_requests` as superseded. **Only the superuser applies directly** (stored as an approved request for the trail); everyone else's change is `pending` in Persetujuan (`type=attendance` in `/api/hr/requests` and in bulk approval) and is re-checked when approved. Refused (422): future days, before join date, leave days, half-day and served-shift days. Approved changes are not cancelled — a new change replaces them. Koreksi Kehadiran's old no-approval "Tandai Hadir (Lupa Absen)" action was replaced by this dialog
- **Arriving late and leaving early cost the same thing: the pay for the minutes not worked.** On every present day that carries `is_late` / `is_early_leave` (both already exclude the grace / tolerance window), **lateness up to 35 minutes from the shift start (30 + 5 grace, `service.AttendanceCutLateFreeMinutes`) costs no pay — only the `late` performance points; beyond it the whole lateness counts, from the shift start** (early leave has no such allowance, so its points tiers — migration 106, `early_leave` 1/11/21/31 min — must start at 1 minute, or a cut early leave scores nothing; before 106 there was no `early_leave` policy at all). Each end is rounded **up** to a 15-minute block on its own (`service.AttendanceCutBlockMinutes`), the sum is capped at the day, and priced as `daily_rate × minutes ÷ that day's paid minutes` — the rostered shift's segments minus `break_minutes`, else the branch's work_start → work_end. Pricing per minute of the day's own length (not via a rounded hourly rate) is what makes a full cut exactly one day's pay. The total is frozen onto `payroll_lines.attendance_cut_minutes` / `attendance_cut_deduction` at generation and subtracted in `CalcLine`; `GET /api/hr/payroll/lines/:id/attendance-cuts` recomputes the per-day breakdown live and flags `stale` when a correction landed after generation. Half-day corrections are skipped here — they already pay through `half_day_deduction`, and cutting them again would charge the day twice. The simulator (`POST /api/hr/payroll/attendance-cut/simulate`, page `/hr/payroll/attendance-cut`) runs hand-entered times through the same `ComputeAnomalies` + `ComputeAttendanceCut`, so it cannot drift from what payroll deducts
- **The health-claim fund is gone (migration 094).** Migration 085's `benefit_fund` type ("Tunjangan Kesehatan": a monthly set-aside paying sick claims, unused part swept to Dana Pensiun) was removed with its claims, sweep, pension payout, page and routes. 094 deletes every `benefit_fund` component and its wage-structure/template assignments (payroll snapshots keep their own name/type copy) and drops the type. Accounts 21100 Dana Kesehatan / 21200 Dana Pensiun keep their balances for manual clearing and are no longer `is_system`. A health allowance paid in salary is just an ordinary `allowance` component. Do not reintroduce health claims
- **Dana Kesejahteraan (migration 090, `service/welfare_fund.go`) is the employer retirement fund.** `wage_components.type = 'welfare_fund'` is an employer contribution per pay period — it never enters gross/net. The payroll poster (same transaction as the payroll entry, right after the health fund) books the period's `welfare_fund` component snapshots as `Dr Beban Gaji - <cabang> / Cr Dana Kesejahteraan Karyawan 21300` plus one `welfare_fund_movements` contribution per employee (unique per period, so a retry cannot double-credit). Nothing is swept or claimed out of it. The whole balance is paid out (`POST /api/hr/welfare-fund/employees/:id/payout`, manager-only) only for a non-active employee and only once none of their payroll periods is open/unposted. It has its **own table on purpose**: the health fund's idempotency and final-month checks count `contribution` rows across all of `benefit_fund_movements`, so a third fund there would make them skip health postings. UI: employee page → "Dana Kesejahteraan" tab (`GET /api/hr/welfare-fund/employees/:id`). (094 later removed the `benefit_fund` component 090 had renamed to "Tunjangan Kesehatan".)
- **Masa percobaan (migration 092)**: `employees.employment_type` is `permanent` (tetap/PKWTT), `contract` (kontrak/PKWT) or `probation`. Probation lasts 1 month: the server always sets `contract_end_date = service.ProbationEndDate(join_date)` (join + 1 month, clamped to month end) and ignores any date the client sends. It ends via `transition-permanent` (allowed from contract or probation; from probation `permanent_since` stays NULL so THR tenure counts from the join date) or by editing the type to kontrak. Probation is THR-eligible (only `contract` is excluded). The notifier raises `hr:probation` for probations ending within 7 days or overdue (links to `/hr/probation`)
- **Probation is paid daily in cash, outside payroll (migration 099, `service/probation.go`, `handler/hr_probation.go`, page `/hr/probation`).** Each payment is one `probation_daily_payments` row (unique per employee + day while `paid`; amount defaults to the wage structure's `daily_rate` on that date; branch frozen on the row) and one entry `Dr Beban Gaji - <cabang> / Cr Kas` (source `probation_pay`); cancelling (manager) keeps the row and appends a reversal dated today. A day is payable from the join date to the probation end, or to today while still `probation` (an overdue decision does not stop the pay); never in the future. `employees.probation_end_date` outlives the transition — a trigger copies `contract_end_date` into it whenever the row is a probation, and `transition-permanent` sets it to the day before the effective date (`ClampProbationEnd`). **Payroll must not pay those days again**: `ProbationWindowForPeriod` overlaps the period with [join, probation end] (to the period end while still on probation), `ProratedBaseSalary` pays base × non-probation days ÷ period days, and leave / Alpha / half-day / late-early cuts only look at the days from `PaidFrom`. The day count is frozen on `payroll_lines.probation_days`. A line wholly in probation with nothing to pay or recover is not generated. Keep `service.GenerateLines` and `handler.regenerateSingle` in step. Allowances, bonuses and overtime on the wage structure still pay through payroll, so leave them off a probationer's structure unless intended
- **UI vocabulary: leave is "Libur", public holidays are "Libur Nasional".** Leave was relabelled from "Cuti"; public holidays read "Libur Nasional" so the two never share a label, and a closed branch's day (`closed`) reads "Tutup" / "Cabang Tutup" — never "Libur", since nobody took a day off. Only labels changed — the `leave` status, the manpower-planning `'cuti'` day status, the `cuti` tab key, leave-type *data* (e.g. "Cuti Bulanan", editable in the UI; renamed from "Cuti Tahunan" by migration 093 — the allowance is monthly, never annual) and the legal wording in generated contracts are untouched — except the PKWT leave clause, which names the monthly allowance ("jatah libur bulanan") instead of "cuti tahunan"
- **A kiosk punch is timed by the server's clock, never the tablet's** (migration 086, `service/device_punch.go`). The Android app sends `age_ms` — how long ago the event was captured, measured on `SystemClock.elapsedRealtime` (monotonic since boot; changing the tablet's date/time does not move it) — and the server stores `received_at − age_ms`. A live check-in is therefore just server time, and an event queued offline is still anchored to the server. `attendance_punches.time_source` records which: `server`, `queued`, or `device` (the device's own clock: an offline event whose tablet rebooted before sending, a pre-`age_ms` app build, and every fingerprint-file import). Without `age_ms`, a device timestamp within 2 min of the server is replaced by server time, more than 5 min in the future is refused, and anything else is kept as `device` — unverified, and shown so on the kiosk. `device_reported_at` keeps what the tablet claimed, so a tampered clock is visible afterwards. `client_event_id` (unique) makes a retry return the original punch instead of logging a second one. **Do not reintroduce trust in the `timestamp` form field**
- **Benefits follow a graded scale, not a cut-off** (migration 087, `service/grade.go`). One company-wide `performance_grades` scale maps the monthly performance score to a pay percentage (e.g. A ≥ 90 → 100%, B ≥ 80 → 75%, C ≥ 70 → 50%, D ≥ 0 → 0%); exactly one tier applies, the highest the score reaches. A component with `grade_linked = true` pays `GradedAmount` = its effective amount × that percentage (half-up to the rupiah); others are untouched, deductions cannot be linked, and a **missing score pays in full**. This replaced the per-component all-or-nothing `min_score` (dropped; the migration seeded `≥X → 100%, else 0%` when all gates shared one X, so pay did not move). `ValidateGradeScale` requires a 0 tier and pay that never rises as the score falls. Payroll resolves the tier once per line and freezes it on `payroll_lines.performance_grade` / `grade_pay_percent` (`FreezePayrollLineGrade`) — editing the scale changes a generated line only when "Perbarui Potongan" re-resolves it (or the line is regenerated). Both `service.GenerateLines` and `handler.regenerateSingle` and `DailyAllowanceForMonth` go through `GradeScale.Resolve` + `GradedAmount`; do not reintroduce a second rule
- **Per-component tier percentages** (migration 088, `performance_grade_component_percents`). A tier may override its `pay_percent` for individual grade-linked components (`GradeTier.ComponentPercents`, keyed by wage component id; `PercentFor`). Kebijakan HRD needs it: Tier B pays Service Charge at 50% but Uang Kerajinan / Insentif Jabatan at 0%. Every payroll path uses `GradedComponentAmount`, never the tier-only `GradedAmount`. `ValidateGradeScale` enforces "pay never rises as the score falls" per component too. Overrides hang off `performance_grades` (cascade), so saving the scale replaces them
- **Service Charge is a per-branch pot, not a fixed amount** (migration 091, `service/service_charge.go`, page `/hr/service-charge`). Before evaluation HR sets, per branch and calendar month, the pot in `service_charge_pools`: a typed amount, or a percentage (`percent_bp`, basis points) of the branch's **net revenue** for the month — the branch's revenue accounts in the journal, composed from `plActivityByAccount` + the account→branch ownership walk (POS revenue is already net of discount), frozen on `revenue_amount` when saved. Which wage component *is* Service Charge lives in the singleton `service_charge_settings` (not a column on `wage_components`, whose `SELECT *` scans would break). Members = active employees of the branch whose wage structure (as of the payroll period's end) carries that component; each gets weight = their grade's `PercentFor(component)` (missing score → 100, component not grade-linked → 100, 0 → excluded), and `SplitByWeight` divides the pot by largest remainder so it is paid out to the rupiah — a forfeited share goes to the rest. Payroll (`GenerateLines` **and** `regenerateSingle`, via `ServiceChargeResolver`) uses the share as the component amount *instead of* amount × grade; a branch with no pool for the month keeps the old rule. Evaluasi Karyawan reads the same `ServiceChargeForBranch`, so screen and payroll cannot disagree. Shares are computed on read; generated lines freeze them, so changing a pot or score after generation is caught up by "Perbarui Potongan". Saving/deleting a pool is refused (409) once the month's period is not `open`
- **Data Historis (migration 096, `service/backfill.go`, page `/hr/backfill`, superuser only)** repairs the months before the attendance system was in use, when every un-punched day was reconciled as Alpha (scores 0, bottom grade, Alpha pay cuts). Per month, a superuser paints days Hadir / Alpa / Libur / back-to-automatic and may fix the month's score. Hadir/Alpa write `attendance_records` with `is_backfill = true` and no punch times; `ExcuseBackfill` (run in `ComputeDay` after `ExcuseServedShift`) keeps a backfilled present day from being flagged `no_punch`, so it costs no points or pay. Libur creates a one-day backdated leave request approved through `ApproveLeave`, so allowance and Alpha rules hold. **Only empty, reconciled-absent and backfilled days are editable** (`BackfillEditable`): a punch, approved leave or manual correction is never overwritten, and the conflict branch of the write re-checks it. After the writes the whole month is re-evaluated (`ReevaluateRange`, all employees), and the preview is the same work in a rolled-back transaction. A score override (`performance_score_overrides`, past months only, note required) is what `RecomputeScore` stores instead of 100 − points, so every reader of `performance_scores` follows it without a change of its own. Payroll lines already generated keep their frozen grade/cuts — regenerate open periods. **Fine control — Ubah Jam** (`service/backfill_times.go`): the superuser can also set a past day's check-in / check-out by hand, on any past day except leave/before-join (punched days included — the one place real punch data is rewritten). `times: [{employee_id, date, check_in_mode, check_in, check_out_mode, check_out, note}]` on preview/apply, mode per slot `keep` / `set` (HH:MM WIB; a check-out earlier than the check-in is the next day) / `clear` / `device`. `set` and `clear` write source `manual` (a cleared slot is `manual` with NULL time), which `RebuildDay` never replaces, so the edit survives every later rebuild; `device` drops the mark and re-derives from `attendance_punches`. The day is then rebuilt (anomalies, permits, served shift) and the month re-evaluated with the rest of the save; a half-day correction is refused (its lost minutes come from the old times), and a day may be painted or timed in one save, not both. Each day is logged before → after. `GET /api/hr/backfill/day?employee_id=&date=` feeds the editor (stored times + sources, flags, shift, raw punches). Also from 096: **nobody is marked absent before their join date** — `ReconcileAbsent` skips those days and `ReevaluateRange` deletes punch-less, unreferenced absences before `join_date` (`DeleteAbsentBeforeJoinDate`)
- **Every day is a work day; only a closed branch excuses one** (Dec 2026, migration 107, `service/branch_closure.go`, `handler/attendance_closures.go`). The outlets open almost every day of the year, so a public holiday is an ordinary day: no punch and no leave is Alpa. HR marks the days a branch (or every branch, `branch_id` NULL) is closed on **Kalender Operasional** (Pengaturan Absensi, `OperatingCalendar.jsx`; the same calendar adds/removes `public_holidays`, which now drive the holiday uang makan only). A closed day is stored as `attendance_records.status = 'closed'` (never set by hand): `ReconcileAbsent` first syncs the day (`DeleteStaleClosedRecords` drops punch-less `closed` rows of a branch no longer closed, `MarkClosedAbsences` turns automatic Alpa of a closed branch into `closed` — manual or backfilled Alpa is kept), then writes `closed` instead of `absent` for the closed branch. A punch on a closed day makes it present as usual. Leave skips closed days (`ClosedDaySetInRange` in every `WorkingDaysInRange` / `CountWorkingDays` caller — cost 0, no leave row). Creating or deleting a closure for a day before today re-evaluates its whole points period (`ApplyClosureChange` → `ReevaluateRange`) and is refused (409) once that payroll period is not `open`; today and later are read live by the roster/history and written by the nightly run. The roster's arrival is `closed`, the history marks the day `closed` with `closed_reason` even before reconciliation, Data Historis locks it (`BackfillClosed`), and the attendance list's group filter is `closed`. The legacy `holiday` status (only ever written by dev seeds) reads as closed everywhere. Generated payroll lines keep their frozen figures — "Perbarui Potongan" catches them up
- **Fingerprint-import branches are judged only up to their last import** (migration 102, `service/attendance_batch.go`). A branch without a kiosk sends a fingerprint file once a month; judged nightly it would be all Alpa until the file lands, so every score sat at 0. `branches.attendance_mode = 'batch'` with `attendance_data_through` (NULL = no import yet): a later day is **pending** — `ReconcileAbsent` does not mark it Alpa and `evaluateRecord` returns without judging it (`BatchAttendance.Pending`, loaded once per pass into `evalSettings`). `FingerprintConfirm` advances the date per batch branch to the last work day the file touched (never backwards, never past yesterday) and `ApplyBatchImport` re-evaluates from the start of the points period holding the first newly covered day, so who did not punch becomes Alpa then and grace/streaks are recounted. `ReevaluateRange` deletes the nightly Alpa still sitting on pending days (`DeletePendingBatchAbsences`: punch-less, no manual slot, not backfill). Set per branch on Pengaturan Absensi → Sumber Absensi Cabang (`GET/PUT /api/hr/attendance/branch-modes[/{id}]`, re-evaluates from the affected period start). Pending days carry no Alpha pay cut either, since there is no absent row — "Perbarui Potongan" after the import catches payroll up
- **Every pay period starts from freshly evaluated scores.** `service.RefreshPeriodScores` (= `ReevaluateRange` over the points period, to yesterday) runs at the start of `GenerateLines`, before a single-line regenerate, and on "Perbarui Potongan" — the refresh then re-resolves each line's grade from the fresh score (decided Dec 2026: a frozen grade kept paying a D for violations already corrected away). Evaluasi Karyawan defaults to the pay period today falls in (`GET /api/hr/performance/scores` without `month`), its "Evaluasi Bulan Ini" re-evaluates that period (not the calendar month), and the breakdown (`GET …/employees/:id/performance` → `breakdown`, `attendance`, per-violation `still_applies`) shows 100 − points, overrides and stale deductions
- **Kebijakan HRD AA (HRD-AA-001, migration 088, `service/hr_policy.go`)**. Settings live in the singleton `hr_policy_settings` (edited on HR Settings, `GET/PUT /api/hr/policy-settings`). (1) **Payroll cut-off**: a period for month M covers `cutoff+1` of M-1 → `cutoff` of M (default 25 → 26–25; 0 = calendar month), via `ResolvePayrollPeriodBounds`, which also starts the period the day after the previous period's `end_date` so the switch-over never pays a day twice. The **performance score follows the same window** (decided Dec 2026 after payroll review — the score used to run 1st–end of month, so a December line's grade counted days up to the 31st): the score labelled M covers `cutoff+1` of M-1 → `cutoff` of M (`service.PointPeriod` / `PointPeriodRange`, the same arithmetic as `LeavePeriodOf` / `LeavePeriodRange`). `RecomputeScore(day)` files a day under its period's label (a label itself is inside its period, so passing one works); per-policy caps (`max_occurrences_per_month`) and the absence grace count per points period; the scores list, employee breakdown, payroll line review, payslip offenses, kasbon `current_score`, Data Historis grid and Penyesuaian Evaluasi (`EvaluationPeriodRange`) all read that window. Data Historis still paints and re-evaluates calendar-month grids (`EvaluationRange`). Never reintroduce a calendar-month sum of `performance_violations` next to a stored score. Note the employee handbook (`Aturan-Absen-Potongan-Poin.pdf`, §4.1 "Setiap tanggal 1…") predates this. (2) **Kasbon has no policy conditions** (removed Dec 2026): eligibility is a verbal agreement between management and staff, so create/edit/approve only check the data itself (amount > 0, installments sum to the total, months within `service.MaxRepaymentMonths`). `kasbons.score_at_request` / `approval_track` remain on old rows but are no longer written or shown. `GET /api/hr/kasbons/:id` returns `current_score` (the employee's running score this month, `service.CurrentMonthScore`), shown in the approval modal and on a pending kasbon's detail page for reference only. `GET /api/hr/kasbons/outstanding` (`ListKasbonOutstanding`) returns, per employee, what is still owed on processed kasbon (amount − deducted installments) plus the total; the Kasbon dashboard shows it at the bottom. (3) **Leave that costs points and pay**: a leave day of an unpaid, non-quota type → rule `unpaid_leave` (Izin Satu Hari, −8); a day of a `leave_types.requires_doctor_note` type (Sakit) whose request has no `leave_requests.has_doctor_note` → rule `sick_no_note` (−8). Payroll's `LeavePayCut` charges unpaid days at 1× daily rate (**2× on Saturday/Sunday**) and sick-without-note days at 1×. `ApproveLeave` and `PUT /api/hr/leave-requests/:id/doctor-note` re-judge days already past (`ReevaluatePastDays`). (4) **Holidays worked pay a normal day; only the uang makan doubles, in cash** (Dec 2026). Holiday days worked **Monday–Friday** (from `public_holidays`) are counted onto `public_holiday_days`; `public_holiday_amount` = days × daily uang makan (sum of `per_present_day` `daily_allowance` components) × (`holiday_multiplier` − 1) — the *extra* cash, since the day's normal 1× is already in the uang makan component (`service.HolidayMealExtra`). Like `daily_allowance` it is handed out on the day, so it **never enters gross/net**: the payslip lists it with the cash items, and `PostDailyAllowancePeriod` books it with the month's uang makan (`ListDailyAllowanceByBranchForPeriod`). It used to be added to gross pay as "Insentif Libur Nasional" — do not put it back. The rate is frozen on `payroll_lines.public_holiday_rate` (lines before 088 carry their daily rate) and read back by `ReviewLine`
- **Business policies go through the policy registry (migration 097, `internal/policy`).** A *policy* is a set of named conditions guarding an action. No policy is registered at the moment (Kebijakan Kasbon was removed in Dec 2026), so Aturan Kebijakan is empty and off the HR dashboard; the framework stays for the next one. Its **conditions are code**: one file per policy in `internal/policy/catalog`, calling `policy.Register(policy.Def[Facts]{…})` with a code (`area.action`), its typed parameters (`ParamDef`, with default/min/max) and its rules (`Rule{Code, Name, DefaultMode, Check}` — `Check` returns "" or the Indonesian reason). Its **state is data**: `policies` (enabled, param overrides) and `policy_rules` (mode per rule: `enforce` refuses, `warn` reports but proceeds, `off` skips), edited on Aturan Kebijakan (`GET /api/hr/policies`, `PUT /api/hr/policies/{code}`, logged in the activity log). Before the action, call `catalog.X.Evaluate(ctx, q, facts)` and answer `d.Err()` with `respondPolicyRefusal` (422, `{error, policy, violations}`); `d.Warnings` are for the UI. State is read through a 30 s in-memory cache (`policy.Invalidate` on save), so a check costs no query; a missing row means the code defaults apply — never "no rules". `policy.Sync` (server start) creates rows for new policies/rules at their defaults and refreshes labels, but **never overwrites enabled/params/mode** and never deletes rows. So: changing a threshold or making a rule advisory is a setting, not a deploy; a new condition is a `Rule` in the file (+ bump `Version`); a new policy is a new file + one `Evaluate` call — **no migration needed**. Rules: `catalog` must not import `service`/`handler` (services must be able to check a policy inside their own transactions) — compute scores/counts first and pass them in the facts; never hard-code a policy's threshold anywhere else (the client reads it from the policy view); a refused action should show **every** failed rule, not the first. `Register` panics on a malformed definition, and `Params.Int` on an undeclared key, so mistakes fail the tests. Tests: pure `Decide(state, facts)` in `catalog/*_test.go`; `policy/policy_test.go` covers sync/save round-trips against the DB
- **Position wage templates never change pay on their own.** `position_wage_templates` holds a role's default base salary / working days / component amounts. It prefills the employee wage form (auto-filled when the employee has no structure yet), and `POST /api/hr/position-wage-templates/:positionId/apply` creates a new dated wage version — exactly the template, inactive components left out — for the selected active employees of that position via `service.CreateWageVersion`; anyone whose open version is dated on/after the effective date is reported as skipped. Editing or deleting a template touches no wage structure
- `wage_components.type = 'daily_allowance'` (e.g. uang makan) is disbursed manually in cash each day, outside payroll. It is still snapshotted into `payroll_line_components` (honouring `calc_method`, so a `per_present_day` rate resolves to rate × present days) and printed on the payslip as information, but it must never enter `allowance_total` / `gross_pay` / `net_pay` — counting it would pay it twice. Use the `service.ComponentType*` constants when switching on the type. **A component named uang makan must be `daily_allowance`** — the wage-component create/update refuses any other type for a name matching `uang\s*makan` (`service.IsMealAllowanceName`); migration 104 retyped the "Uang Makan" that had been created as an `allowance` (and took it back out of open periods' gross/net). The bank Excel's first sheet, **Rincian Gaji**, lists every earning and cut per employee with formula Bruto / Potongan / Bersih and a Selisih column against the system net pay (must be 0), with uang makan after it as information only. Its cost reaches the ledger once a month: the payroll poster (same transaction as the payroll entry) books the period's snapshotted daily_allowance per branch as `Dr Beban Gaji - <cabang>` (memo "uang makan") / `Cr Kas` (`service.PostDailyAllowancePeriod`, source `daily_allowance`, one entry per period). Evaluasi Karyawan shows each employee's month of it beside the score via `service.DailyAllowanceForMonth`, which reuses payroll's rule (rate × present days, scaled by the grade) so the two cannot disagree

---

## API Endpoints (99 total)

**Auth** (3): POST /api/auth/login, /logout, /refresh

**Users** (4): GET/POST /api/users, PUT/DELETE /api/users/:id

**Warehouses** (4): CRUD /api/warehouses

**Vendors** (9): CRUD /api/vendors + GET /api/vendors/:id/history (vendor + invoices it appears on + per-item purchase breakdown with latest/avg price + payable summary — powers the vendor activity page) + CRUD /api/vendors/:id/bank-accounts (transfer destinations; the list endpoint returns each vendor's accounts inline so the vendor page needs one round trip)

**Pembelanjaan Harian** (8): GET /api/daily-purchases (`?branch_id=&from=&to=&status=`), GET /:id, POST (admin + staff), POST /:id/cancel (admin) + CRUD /api/daily-purchase-templates

**Pelacakan Kas** (7): GET /api/cash-tracking?date= (per branch: counts, POS settlement split by payment method, live expected/variance), GET /history, GET /settlement (the payment layer on its own), GET+PUT /drawer-accounts, POST /opening, POST /closing (writes admin only)

**Kas Kecil** (5): GET /api/petty-cash?date= (one row per branch: counts, the movements that should explain them, live expected/variance), GET /history, GET /accounts, POST /opening, POST /closing (both admin only)

**Setoran** (3): GET /api/cash-deposits (`?branch_id=&from=&to=&type=&status=`), POST, POST /:id/cancel (both admin only)

**Items** (10): CRUD /api/items (list rows carry `stock_quantity` + `is_low_stock`; `?low_stock=true` keeps only the ones under their threshold) + GET /:id/last-price + GET /:id/history (purchase invoice lines) + GET /:id/stock-history + GET /:id/stock-detail (warehouse balances, purchases, dispatch usage, monthly/per-type flow — powers the stock item history page) + GET /:id/price-history (purchase price rolled up per unit, per vendor and per month — powers the "Riwayat Harga" tab on both item detail pages; optional `?from=`/`?to=` bound every rollup, and the tab defaults to the last 30 days, but the `range` field in the response reports the item's full data extent *outside* that window so the UI can offer to widen it)

**Accounts** (4): CRUD /api/accounts

**Inventory** (5): CRUD /api/inventory

**Stock History** (1): GET /api/stock-history/:itemId

**Stock Opname** (3): GET list, GET /:id, POST /api/stock-opname

**Stock Transfers** (3): GET list, POST, GET /group/:groupId — /api/stock-transfers

**Invoices** (8): CRUD /api/invoices + POST /:id/pay + POST/DELETE /:id/photo — create takes `is_distributed` + per-line `allocations` for a faktur distribusi; GET /:id returns `is_distributed` and a flat `allocations` list keyed by `invoice_item_id` — the list takes `?status=` (show only one) *and* `?exclude_status=` (CSV, hide several: the page's status picker works by exclusion so dispatch mirror invoices and cancellations can be hidden while browsing everything else)

**Invoice Templates** (4): CRUD /api/invoice-templates

**Dispatch Templates** (5): GET list, GET /:id, POST, PUT /:id, DELETE /:id — /api/dispatch-templates

**Dispatches** (3): GET list, GET /:id, POST /api/dispatches

**Branches** (4): CRUD /api/branches

**Divisions** (4): CRUD /api/divisions

**Division Categories** (3): GET, POST, DELETE /:id — /api/division-categories (POS revenue labels)

**Expense Categories** (3): GET, POST, DELETE /:id — /api/expense-categories (division expense subaccounts)

**Recipes** (5): CRUD /api/recipes + GET /:id detail

**Productions** (2): GET list, POST /api/productions

**Sales** (3): GET, POST, DELETE /:id — /api/sales

**POS Import** (5): POST /parse (returns `batch_id`), POST /confirm (takes `batch_id` — optional, links the audit — and `commissions`), GET list (each import carries an `audit` summary), DELETE /:id, GET /batches/:id (File vs Input audit, reports access) — /api/pos-import

**Account Adjustments** (3): GET, POST, POST /transfer — /api/account-adjustments

**Activity Log** (3): GET, GET /export, DELETE — /api/activity-log

**Enumerations** (3): GET, POST, DELETE /:id — /api/enumerations

**Reports** (9): GET /api/reports/financial, /daily, /inventory-value, /expense-summary + /profit-loss-by-branch (P&L split into one column per branch — see the rule below) + /profit-loss-periodic (the same P&L with one column per **period**: `granularity=month|year`, `range=6m|ytd`, `years=2..5`, optional `branch_id` and `division` — see the rule below) + /price-changes (weighted fixed-basket purchase-price index per week over a range, plus per item/unit first-vs-last price and rupiah impact) + /usage-trend (daily item usage over a range: stock items via dispatch stock_history, non-stock items via invoice lines, with start-vs-end percentage changes) + /stock-movement (per-item, per-day stock change from `stock_history`: `mode=opname` for opname corrections only, `mode=opname_dispatch` to add dispatch usage; optional `warehouse_id`; max 93 days. Selects on `source_type`, never `type` — legacy rows are labelled `SO` / `pemakaian`. Quantities are in the item's base unit, because `stock_history.unit_name` is blank on most opname rows)

**Stats** (3): GET /api/stats, /stats/daily-sales, /stats/stock-flow

**Daily Tasks** (7): GET /api/tasks/daily (the board over a date window), /api/tasks/pending, /api/tasks/definitions; POST /api/tasks/definitions, /api/tasks/daily/complete (manual types only); PUT/DELETE /api/tasks/definitions/:id — core roles only

**Notifications** (1): GET /api/notifications — role-assembled feed behind the navbar bell

**HR KPI** (5): GET/POST /api/hr/kpi, PUT/DELETE /api/hr/kpi/:id, GET /api/hr/kpi/scores?month=YYYY-MM

**HR Contract Templates** (4): GET/POST /api/hr/contract-templates (`?type=pkwt|pkwtt`; a template with a blank `doc_type` is offered for both), PUT/DELETE /api/hr/contract-templates/:id

**Expense Report** (1): GET /api/expense-report

**HR Employees & Positions** (11): CRUD /api/hr/employees + photo upload/delete; CRUD /api/hr/positions + GET /api/hr/employees/:id/attendance-history (HR-gated; the last 30 days as `service.GetAttendanceHistory` builds them — the **same** builder the kiosk's history screen calls, so the employee page tab "30 Hari Terakhir" and the employee always see one record: shift, server-verified times, late/early minutes, missing punches, leave type, permit, and whether an Alpha day was covered by the allowance or unpaid)

**HR Wages** (13): GET/POST /api/hr/wage-components (CRUD); GET/POST /api/hr/employees/:id/wage + GET history; GET/PUT /api/hr/performance-grades (whole scale); GET /api/hr/position-wage-templates, GET/PUT/DELETE /:positionId, POST /:positionId/apply (`{effective_date, employee_ids?}`)

**HR Import** (3): GET template, POST parse, POST confirm — /api/hr/import

**HR Attendance — JWT** (16): GET/PUT /api/hr/attendance (the list hides employees who have left — non-active, after their `resign_date`, or entirely with none — unless `employee_id` or `include_inactive=true` is given; reconciliation and the roster already take active employees only); GET /api/hr/attendance/roster (`?date=&branch_id=` — every active employee with the day's shift, division and `arrival`: not_arrived / upcoming / arrived / leave / closed / no_shift; starts from the roster, not from records, so someone who has not punched is listed. Powers the "Per Shift / Divisi" tab on the attendance page; the kiosk's `device/today` carries the same fields. One rule for both: `service.ArrivalState`, joins in `service.RosterDayJoins`); POST reconcile; GET face/overview (enrollment coverage + device fleet health); fingerprint parse/confirm; work-schedules GET/POST; holidays GET/POST/DELETE; closures GET (`?from=&to=` → `{closures, holidays}`, the Kalender Operasional) / POST (`{date, branch_id|null, reason}`) / DELETE `/{id}`; devices CRUD

**HR Attendance — Device key** (6): POST /api/hr/attendance/device/event (timed by the **server** — see the key rule on kiosk punch time), GET /api/hr/attendance/device/employees/{code}/history (one employee's last 30 days — see the HR employee tab below; device branch, or a visitor who punched on this device in the window), GET /api/hr/attendance/device/today (the branch roster + visitors with today's check-in/out as stored, `check_in_verified` per slot, face photo URLs — the kiosk's "Kehadiran" screen), GET /api/hr/attendance/device/employees (roster + stored face embeddings + `face_photo_url`), POST /api/hr/attendance/device/face (upload enrollment), POST /api/hr/attendance/device/face/sync (diff device's local face store vs server → to_download/to_upload/to_delete/to_reenroll)

**HR Attendance status changes** (5): GET /api/hr/attendance/employees/:id/history (`?to=`, optional `from=` up to 62 days); POST /api/hr/attendance-status-requests (`{employee_id, date, kind, check_in?, check_out?, shift_id?, reason}` → `{id, status, applied}`); POST /:id/cancel (pending only); POST /:id/approve, /:id/reject (manager)

**HR Performance** (9): policies CRUD; GET scores; GET employee performance; POST/DELETE violations; POST evaluate

**HR Data Historis** (3, superuser only — `RequireSuperuser`): GET /api/hr/backfill?month=&branch_id=&q= (month grid: every day classified), GET /api/hr/backfill/day (one day for the time editor), POST /api/hr/backfill/preview (rolled-back dry run), POST /api/hr/backfill/apply

**HR Service Charge** (4): GET /api/hr/service-charge?month=YYYY-MM[&branch_id=] (per branch: live net revenue, saved pool, members + shares; plus the configured component, candidates and the month's payroll period state); PUT /api/hr/service-charge (`{branch_id, month, input_mode: amount|percent, amount?, percent?, note?}`); DELETE /api/hr/service-charge?branch_id=&month=; PUT /api/hr/service-charge/component (`{wage_component_id|null}`)

**HR Leave** (12): leave-types CRUD; leave-requests GET/POST/cancel/approve/reject/bulk-approve/bulk-reject; employee leave-balance GET (`?year=` → twelve monthly balances) / PUT (`{month, quota_days}` override); GET /api/hr/leave-balances?month= (every active employee — the unused-leave indicator); employee leave-requests GET

**HR Requests list** (1): GET /api/hr/requests (`?types=leave,overtime,permission,shift&status=&branch_id=&month=YYYY-MM&q=&sort=asc|desc&page=&limit=` ≤ 100 → `{data, page, limit, total}`) — one UNION ALL over the four request tables, paginated and searchable (employee name/code, reason, leave type, permit label, shift names). The **only** list the Pengajuan and Persetujuan pages read; the per-type list endpoints remain for other screens. A branch operator is forced onto their branch and never gets shift changes (`handler/hr_requests.go`)

**HR Shifts** (10): GET /api/hr/manpower-planning (`?date=&days=&branch_id=` — now carries each day's shift + pending change, each employee's division/DO flag, each branch's shifts and divisions); CRUD /api/hr/shifts; PUT /api/hr/shift-assignments (`{entries:[{employee_id,date,shift_id|null,division_id|null}], reason}`, atomic; response says per cell `applied`/`pending`/`unchanged`); GET /api/hr/shift-change-requests; POST /:id/approve|reject (manager); PUT /api/hr/employees/:id/shift-profile (home division + DO flag)

**HR Masa Percobaan** (4): GET /api/hr/probation (`?branch_id=` → `{today, employees, ended_recently}`), GET /api/hr/probation/payments (`?employee_id=&branch_id=&from=&to=&include_cancelled=`), POST /api/hr/probation/payments (`{employee_id, pay_date?, amount?, note?}`), POST /api/hr/probation/payments/:id/cancel (`{reason}`, manager)

**HR Kasbon** (10): GET/POST /api/hr/kasbons; GET/:id; PUT/:id; POST process/cancel/approve/reject; manager-only PUT /:id/manage + POST /:id/void (edit / cancel a pending, approved **or processed** kasbon, reason required — see the kasbon rule)

**HR Payroll** (15): periods GET/POST/:id/lines/regenerate-line/refresh-deductions/close/mark-paid/post-accounting; lines review/unreview/payslip/attendance-cuts; attendance-cut/simulate; period payslips (single PDF, two slips per A4-landscape page — cut down the middle for two A5-portrait slips)

**HR Payroll settings** (2): GET /api/hr/payroll-settings (HR roles), PUT /api/hr/payroll-settings (`{overtime_multiplier}`, admin/manager, 1–5, logged)

**HR Policies** (3): GET /api/hr/policies (every registered `hr` policy with params, rules and current state); GET/PUT /api/hr/policies/{code} (`{enabled, params: {key: int}, modes: {rule: enforce|warn|off}}` — an omitted param returns to its default, an omitted rule keeps its mode; 400 on a value out of range or a cross-param violation). `/api/hr/policy-settings` now carries only `payroll_cutoff_day`

**HR Settings** (3): GET/PUT /api/hr/settings; POST /api/hr/settings/logo — HR roles (this is where the company data feeding payslips *and* generated documents lives)

**HR Documents** (7): POST /api/hr/documents/generate?format=docx|pdf (render of PKWT/PKWTT/Surat Peringatan/Paklaring, legally-compliant Indonesian templates — see `service/hrdoc*.go`); GET/POST /api/hr/documents/next-number (peek / reserve the running letter number); GET/POST /api/hr/employees/:id/documents (list/upload signed docs); GET /api/hr/employees/:id/documents/:docId/download; DELETE /api/hr/employees/:id/documents/:docId

_(HR total: ~80 endpoints; grand total: ~177)_

### Daily tasks, notifications, and staff KPIs
The back office owns a few duties that must happen every day — record the day's purchasing, import each branch's POS sales — and they are **shared**: whoever gets to one does it for everyone, so a task belongs to the organisation and a date, not a person.

**Completion is derived, never ticked.** A purchase invoice dated D (type `purchase`, not cancelled) satisfies D's purchasing task; a POS import satisfies branch B's task for its date. `pos_imports` carries no `branch_id` — the branch is implied by the accounts its lines post to — so `service.posImportDoneByBranch` resolves it with the same recursive walk down the chart of accounts that `handler.accountBranchOwnerSQL` uses for the branch P&L. Deriving is what keeps the board honest: it cannot report "done" when the work wasn't, needs no backfilling, and scores existing history the first time it is read. Only `manual` definitions write `daily_task_completions`; `service.CompleteManualTask` **rejects** a tick on a derived type rather than letting it contradict the data.

**`due_offset_days` is not the same as `grace_days`.** A duty is actionable from `task_date + due_offset_days`, and overdue once `today > task_date + due_offset_days + grace_days`. POS import carries an offset of 1 because the sales data only lands the following morning — so today's board shows *yesterday's* POS imports as due, and today's are not listed at all. Instances that are not yet actionable are omitted entirely rather than shown pending: nagging about work that cannot be done is noise, and counting it as missed would drag the completion rate down for a day nobody could have worked.

`scope = per_branch` expands to one instance per branch at query time, so opening a branch immediately carries its duties. `starts_on` is the first date a duty applies — NULL for the seeded ones (purchasing and POS import have always been expected, so history is judged), and defaulted to today for a duty someone invents now, since nobody should log in to a backlog of failures for a rule that did not exist yesterday.

`invoices.created_by` was added by migration 058 for per-person attribution and backfilled from `activity_log`; note the comparison is **case-insensitive** because 048 normalised the log's action casing to lowercase. KPIs split deliberately between team and personal metrics: `completion_rate` measures the desk (identical for everyone — pinning a shared missed day on one individual would be fiction), while `same_day_rate` and `completed_count` are personal. A person is reached through `employees.user_id`; unlinked employees simply have no scorecard.

The bell (`GET /api/notifications`) is assembled per role: operational roles get overdue tasks and low stock, managers additionally get the approval queues, HR roles get expiring contracts and unreviewed payroll lines. The badge counts `alert` and `warn` only. `RestrictHRRole` allowlists `/api/notifications` (so the HR role gets its own queues) but not `/api/tasks/*`.

### HR document generation
Reusable **contract condition templates** (`hr_contract_templates`) preset the *ketentuan* half of a PKWT/PKWTT — position, place of work, wage, job description, term length — so hiring several people into the same role doesn't mean retyping terms that then disagree. Applying one fills the form and leaves every field editable. The term is stored as `contract_months`, not an end date, because a template is reused months apart from whatever start date the contract gets. Company-level values (letterhead, signatory, working hours, payment wording) are deliberately **not** duplicated here — they come from `hr_settings`, and a second copy is how the two would drift.

Only per-letter fields live on the generator form. Everything that belongs to the *company* — letterhead, contact details, signing city, signatory, standard working hours, payment wording, PKWTT probation length — is configured once in `hr_settings` and merged server-side by `handler.applySettingsDefaults`; a value the request does send still wins, so one-off overrides remain possible. Letter numbers come from `doc_number_format` + `doc_number_counter`: `GET /api/hr/documents/next-number` previews without advancing, `POST` claims the value and increments in a single UPDATE (so two people generating at once cannot collide). The frontend previews on load and claims only after the first successful download of a letter, which is why downloading both DOCX and PDF of the same letter burns one number, not two. `service.FormatDocNumber` owns the placeholder vocabulary; `HRSettings.jsx` mirrors it for the live preview only.

---

## Role-Based Access

- **superuser**: Every capability without exception, approvals included — the one role that is both admin and manager. Not seeded: an existing deployment already has an admin, and that admin promotes whoever should hold it (migration 067 only widens the CHECK). The navbar turns dark red (`.navbar-superuser`) for the whole session so the elevated login is visible on every page rather than only on the users screen.
- **admin**: Full access to every module.
- **manager**: Same as admin, **plus** the exclusive right to approve/reject kasbon, leave and overtime requests. Approval is the one capability no other role has.
- **staff**: Same reach as admin — items, inventory, invoices, accounts, branches, users, HR — **except** reports (`/api/reports/*`, `/api/expense-report`) and the activity log. Cannot approve requests.
- **hr**: Confined to the HR module. Gets its own navbar and its own dashboard (`HRDashboard`, a shortcut map of every HR page) instead of the operational one. Cannot approve requests.
- **store_manager**: Attendance record entry/correction only (`RequireAttendanceAccess`); rejected everywhere else.
- **branch_operator**: One branch's HR paperwork — check and correct attendance, file leave / overtime / kasbon requests for that branch's employees. Approves nothing, cannot process (disburse) a kasbon, cannot open employee profiles, wages, payroll or anything outside HR. Its own navbar and dashboard (`BranchOperatorDashboard`). Scoped twice, both closed by default: `middleware.RestrictBranchOperator` admits only the `METHOD /path` entries on `branchOperatorRoutes` (asserted by `TestBranchOperatorRoutes`), and it puts the operator's branch — re-read from `users.branch_id` on **every request**, not carried in the JWT, so reassignment is immediate — into the context. Every handler on that list must then either force its list onto `scopedBranch(r)` or call `requireEmployeeInScope` on the employee the request is about (`handler/branch_scope.go`). **Adding a route to the allowlist without one of those two leaks other branches' data.** The frontend mirrors it with `ConfineBranchOperator` in `App.jsx`. The operator is kept off `/profile` because it saves through `PUT /api/users/:id`
- **device-key**: Machine accounts for fingerprint/face attendance devices; authenticated via `X-Device-Key` header (no JWT); access only to `/api/hr/attendance/device/*` endpoints.
- Roles are named as constants in `middleware/auth.go` and every gate is built from one `gate(...)` helper, so adding a role means touching that file and nothing else. **`superuser` is not listed in any gate** — `hasRole` short-circuits on it, so a role defined as "all capabilities" cannot drift out of a gate added later. The exported `middleware.HasRole` carries the same bypass for the few handlers that check a role inline instead of behind a gate. The gates are `RequireAdmin` / `RequireAdminOrManager` (admin+manager), `RequireCoreAccess` (admin+manager+staff), `RequireHRAccess` (admin+manager+staff+hr), `RequireReportsAccess` (admin+manager), `RequireManager` (approvals), `RequireAttendanceAccess`, and `DeviceAuth`.
- **`RestrictHRRole` is the exception to per-route gating**: most non-HR routes are deliberately open to every authenticated user, so scoping the `hr` role by adding middleware to each of them would mean getting it right on every future route. Instead it sits once at the top of the protected group and denies the `hr` role anything outside an allowlist (`/api/hr/*`, `/api/auth/*`, branches, divisions, accounts) — closed by default. Do not "fix" this by scattering per-route checks.
- The frontend mirrors all of this in `client/src/roles.js` (`canUseHR`, `canViewReports`, `canUseCore`, `canApprove`, `isAdminRole`, `isHROnly`, `isSuperuser`, `isBranchOperator`, `canUseBranchHR`) — used by the `RequireHR` / `RequireReports` / `RequireCore` route guards and to build the navbar. Pages that gate a single button (delete invoice, cancel a daily purchase or setoran, record a petty cash count, clear the activity log, approve a request) must call `isAdminRole()` / `canApprove()` rather than comparing `role === 'admin'` inline — the inline form is how superuser silently loses a capability. Hidden links are a courtesy; the server is the control.

---

## Environment Variables

`server-go/.env`:
```
DB_HOST=localhost
DB_PORT=5432
DB_NAME=inventory_app
DB_USER=postgres
DB_PASSWORD=seesaw
JWT_SECRET=inventory_secret_change_in_prod
PORT=5000
```

For Go, build DATABASE_URL from these: `postgres://user:pass@host:port/dbname`

---

## Production Deployment (Ubuntu VPS)

- **OS**: Ubuntu 22.04 LTS
- **Process manager**: PM2 (`deploy/ecosystem.config.cjs`, untracked; copy `ecosystem.config.example.cjs`) running the Go binary `server-go/api`
- **Web server**: Nginx (`deploy/nginx.conf`) — reverse proxy `/api/` to port 5000, serves `client/dist/` as static, `/uploads/` as file alias
- **SSL**: Let's Encrypt (Certbot)
- **Backups**: `deploy/backup.sh` — daily pg_dump + uploads tarball, 30-day retention
- **Uploads dir**: `/var/www/inventory-app/uploads` (`UPLOADS_DIR`) — persisted across deploys. It used to be `server/uploads`; `deploy.sh` moves an existing folder once and leaves a symlink at the old path, so a live nginx alias or PM2 env still naming it keeps working until updated

---

## Locale & Conventions

- All UI text: **Indonesian** (`id-ID`)
- Currency: IDR, BigInt cents in DB, `Intl.NumberFormat('id-ID', ...)` in UI
- Dates: ISO 8601 in DB, locale-formatted in UI
- Timestamps: `TIMESTAMPTZ` (UTC)
- Primary keys: UUID (`gen_random_uuid()` in SQL, `uuid.New()` in Go)
- Hard deletes only
- Default credentials: `admin` / `admin123`
