# Frontend reference

> Detail moved out of CLAUDE.md. Pages, components, templates page, HR navigation, API layer.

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
| OvertimeSettings | `/hr/overtime-settings` | HR roles view; admin/manager save ("Pengaturan Lembur": the **default** overtime multiplier for new employees, `payroll_settings.overtime_multiplier`, 1–5, 2.5 since migration 105). **Overtime is priced per employee** (migration 105): `employees.overtime_multiplier` (1–5), overtime per hour = hourly rate (base ÷ 26 ÷ branch hours) × that. Set in onboarding (Kepegawaian step, prefilled from the default; `overtime_multiplier` on `POST/PUT /api/hr/employees`, omitted = default on create / unchanged on update; HR import takes the default) and edited on the employee's Gaji tab (`PUT /api/hr/employees/{id}/overtime-rate`, HR roles, logged). The Gaji tab shows the rate from `GET …/wage` → `overtime`. Every payroll path takes it through `LoadMultipliers(...).ForEmployee(...)` (generation, `regenerateSingle`, `ReviewLine`, refresh, line detail) — use that, never the bare global, for an overtime amount. The multiplier is not frozen on payroll lines: changing it (Gaji tab or employee edit) re-prices the employee's **open** lines in the same transaction (`service.ResyncOvertimeOnOpenLines`); closed periods keep what they paid. **Overtime hours on a generated line follow the approved requests** (migration 108, `service/payroll_overtime.go`): `payroll_lines.overtime_request_hours` is the approved total the line was last synced to, so `overtime_hours − overtime_request_hours` is the reviewer's correction. Approving (single or bulk, both via `handler.approveOvertimeInTx`), cancelling or deleting an approved request re-prices the employee's open lines at once, moving the hours by the change in approved hours only; "Perbarui Potongan" does the same sync; regenerating a line keeps its overtime days and the hour correction (`service.KeptOvertime`). A reviewed line whose net moves is unreviewed. A request dated in a closed period never reaches payroll. **Overtime is 2.5× for everyone** (migration 109 set every employee and the default to 2.5 and re-priced open lines; 105 had copied the old 1.5 onto the whole roster); `LoadMultipliers` falls back to 2.5 |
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

