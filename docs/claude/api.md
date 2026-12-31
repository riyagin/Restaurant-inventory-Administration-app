# API endpoints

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
