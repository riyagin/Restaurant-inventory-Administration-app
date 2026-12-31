# Database tables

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
