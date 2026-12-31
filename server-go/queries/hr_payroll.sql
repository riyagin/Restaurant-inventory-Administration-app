-- ── Payroll Settings ─────────────────────────────────────────────────────────

-- name: GetPayrollSettings :one
SELECT id, overtime_multiplier, holiday_multiplier
FROM payroll_settings
WHERE id = 1;

-- name: UpdatePayrollOvertimeMultiplier :one
-- Upsert: the singleton is seeded by migration 012, but a missing row must not
-- make the save silently do nothing.
INSERT INTO payroll_settings (id, overtime_multiplier)
VALUES (1, sqlc.arg(overtime_multiplier))
ON CONFLICT (id) DO UPDATE SET overtime_multiplier = EXCLUDED.overtime_multiplier
RETURNING id, overtime_multiplier, holiday_multiplier;

-- ── Payroll Periods ──────────────────────────────────────────────────────────

-- name: CreatePayrollPeriod :one
INSERT INTO payroll_periods (id, period_month, start_date, end_date, status, created_by)
VALUES (gen_random_uuid(), $1, $2, $3, 'open', $4)
RETURNING id, period_month, start_date, end_date, status, created_by, closed_at, paid_at, created_at;

-- name: GetPayrollPeriodByID :one
SELECT id, period_month, start_date, end_date, status, created_by, closed_at, paid_at, created_at
FROM payroll_periods
WHERE id = $1;

-- name: GetPayrollPeriodByMonth :one
SELECT id, period_month, start_date, end_date, status, created_by, closed_at, paid_at, created_at
FROM payroll_periods
WHERE period_month = $1;

-- name: ListPayrollPeriods :many
SELECT
    p.id, p.period_month, p.start_date, p.end_date, p.status, p.created_by,
    p.closed_at, p.paid_at, p.created_at,
    COALESCE(SUM(l.net_pay), 0)::bigint        AS total_net,
    COALESCE(SUM(l.gross_pay), 0)::bigint       AS total_gross,
    COUNT(l.id)::int                            AS line_count,
    COUNT(l.id) FILTER (WHERE l.reviewed)::int  AS reviewed_count
FROM payroll_periods p
LEFT JOIN payroll_lines l ON l.payroll_period_id = p.id
GROUP BY p.id
ORDER BY p.period_month DESC;

-- name: GetPayrollPeriodSummary :one
SELECT
    COALESCE(SUM(l.gross_pay), 0)::bigint AS total_gross,
    COALESCE(SUM(l.net_pay), 0)::bigint AS total_net,
    COALESCE(SUM(l.component_deduction_total + l.kasbon_deduction + l.unpaid_leave_deduction + l.half_day_deduction + l.attendance_cut_deduction), 0)::bigint AS total_deductions,
    COUNT(l.id)::int AS line_count,
    COUNT(l.id) FILTER (WHERE l.reviewed)::int AS reviewed_count
FROM payroll_lines l
WHERE l.payroll_period_id = $1;

-- name: DeletePayrollPeriod :exec
DELETE FROM payroll_periods WHERE id = $1;

-- name: ClosePayrollPeriod :one
UPDATE payroll_periods
SET status = 'closed', closed_at = now()
WHERE id = $1
RETURNING id, period_month, start_date, end_date, status, created_by, closed_at, paid_at, created_at;

-- name: MarkPayrollPeriodPaid :one
UPDATE payroll_periods
SET status = 'paid', paid_at = now()
WHERE id = $1
RETURNING id, period_month, start_date, end_date, status, created_by, closed_at, paid_at, created_at;

-- ── Payroll Lines ────────────────────────────────────────────────────────────

-- name: CreatePayrollLine :one
INSERT INTO payroll_lines (
    id, payroll_period_id, employee_id, wage_structure_id,
    base_salary, daily_rate, overtime_days, public_holiday_days,
    overtime_amount, public_holiday_amount, allowance_total, bonus_total,
    component_deduction_total, kasbon_deduction, unpaid_leave_days,
    unpaid_leave_deduction, gross_pay, net_pay, performance_score,
    overtime_hours, overtime_hourly_rate, overtime_hourly_amount,
    half_day_hours, half_day_deduction,
    attendance_cut_minutes, attendance_cut_deduction
)
VALUES (
    gen_random_uuid(), $1, $2, $3,
    $4, $5, $6, $7,
    $8, $9, $10, $11,
    $12, $13, $14,
    $15, $16, $17, $18,
    $19, $20, $21,
    $22, $23,
    $24, $25
)
RETURNING *;

-- name: GetPayrollLineByID :one
SELECT * FROM payroll_lines
WHERE id = $1;

-- name: GetPayrollLineByPeriodEmployee :one
SELECT * FROM payroll_lines
WHERE payroll_period_id = $1 AND employee_id = $2;

-- name: ListPayrollLinesForPeriod :many
SELECT
    l.id, l.payroll_period_id, l.employee_id, l.wage_structure_id, l.base_salary, l.daily_rate,
    l.overtime_days, l.public_holiday_days, l.overtime_amount, l.public_holiday_amount,
    l.allowance_total, l.bonus_total, l.component_deduction_total, l.kasbon_deduction,
    l.unpaid_leave_days, l.unpaid_leave_deduction, l.gross_pay, l.net_pay,
    l.performance_score, l.reviewed, l.reviewed_by, l.reviewed_at, l.review_note,
    l.overtime_hours, l.overtime_hourly_rate, l.overtime_hourly_amount,
    l.half_day_hours, l.half_day_deduction,
    l.attendance_cut_minutes, l.attendance_cut_deduction, l.probation_days,
    l.unused_leave_days, l.unused_leave_amount,
    -- Uang makan paid in cash (information only, never in gross / net).
    COALESCE((SELECT SUM(c.amount) FROM payroll_line_components c
              WHERE c.payroll_line_id = l.id AND c.type = 'daily_allowance'), 0)::bigint AS daily_allowance_total,
    e.full_name AS employee_name, e.employee_code,
    e.position_id, pos.name AS position_name,
    e.branch_id, b.name AS branch_name
FROM payroll_lines l
JOIN employees e ON e.id = l.employee_id
LEFT JOIN positions pos ON pos.id = e.position_id
LEFT JOIN branches b ON b.id = e.branch_id
WHERE l.payroll_period_id = $1
  AND (sqlc.arg('q')::text = '' OR lower(e.full_name) LIKE '%' || lower(sqlc.arg('q')) || '%'
       OR lower(e.employee_code) LIKE '%' || lower(sqlc.arg('q')) || '%')
  AND (sqlc.narg('position_id')::uuid IS NULL OR e.position_id = sqlc.narg('position_id'))
  AND (sqlc.narg('branch_id')::uuid IS NULL OR e.branch_id = sqlc.narg('branch_id'))
ORDER BY
    CASE WHEN sqlc.arg('sort')::text = 'net_pay' AND sqlc.arg('order')::text = 'asc'  THEN l.net_pay END ASC,
    CASE WHEN sqlc.arg('sort')::text = 'net_pay' AND sqlc.arg('order')::text = 'desc' THEN l.net_pay END DESC,
    CASE WHEN sqlc.arg('sort')::text = 'name'    AND sqlc.arg('order')::text = 'desc' THEN e.full_name END DESC,
    e.full_name ASC;

-- name: CountUnreviewedLines :one
SELECT COUNT(*) FROM payroll_lines
WHERE payroll_period_id = $1 AND reviewed = false;

-- name: ListPayrollLineBranchTotals :many
SELECT e.branch_id, COALESCE(SUM(l.gross_pay), 0)::bigint AS total_gross,
       COALESCE(SUM(l.net_pay), 0)::bigint AS total_net,
       COALESCE(SUM(l.kasbon_deduction), 0)::bigint AS total_kasbon
FROM payroll_lines l
JOIN employees e ON e.id = l.employee_id
WHERE l.payroll_period_id = $1
GROUP BY e.branch_id;

-- name: UpdatePayrollLineReview :one
UPDATE payroll_lines
SET overtime_days = $1, public_holiday_days = $2,
    overtime_amount = $3, public_holiday_amount = $4,
    bonus_total = $5, gross_pay = $6, net_pay = $7,
    reviewed = true, reviewed_by = $8, reviewed_at = now(), review_note = $9,
    overtime_hours = $10, overtime_hourly_amount = $11, allowance_total = $12
WHERE id = $13
RETURNING *;

-- name: UnreviewPayrollLine :one
UPDATE payroll_lines
SET reviewed = false, reviewed_by = NULL, reviewed_at = NULL
WHERE id = $1
RETURNING *;

-- name: DeletePayrollLine :exec
DELETE FROM payroll_lines WHERE id = $1;

-- name: ListPayrollLinesForRefresh :many
-- Every line of a period with the employee's name and branch, for re-deriving
-- the attendance/leave deductions from the current records.
SELECT l.*, e.full_name AS employee_name, e.branch_id
FROM payroll_lines l
JOIN employees e ON e.id = l.employee_id
WHERE l.payroll_period_id = $1
ORDER BY e.full_name;

-- name: UpdatePayrollLineDeductions :exec
-- Re-derived attendance/leave deductions, the re-resolved score and grade with
-- the component totals they move, plus the amounts CalcLine derives from the
-- line's own inputs (see service.RefreshPeriodDeductions). The reviewer-entered
-- inputs (overtime days, holiday days) are left as they are; overtime hours move
-- only by the change in approved overtime requests (service.SyncOvertimeHours).
UPDATE payroll_lines
SET allowance_total          = sqlc.arg(allowance_total),
    overtime_hours           = sqlc.arg(overtime_hours),
    overtime_request_hours   = sqlc.arg(overtime_request_hours),
    bonus_total              = sqlc.arg(bonus_total),
    component_deduction_total = sqlc.arg(component_deduction_total),
    performance_score        = sqlc.narg(performance_score),
    performance_grade        = sqlc.narg(performance_grade),
    grade_pay_percent        = sqlc.narg(grade_pay_percent),
    overtime_amount          = sqlc.arg(overtime_amount),
    overtime_hourly_amount   = sqlc.arg(overtime_hourly_amount),
    public_holiday_amount    = sqlc.arg(public_holiday_amount),
    gross_pay                = sqlc.arg(gross_pay),
    unpaid_leave_days        = sqlc.arg(unpaid_leave_days),
    unpaid_leave_deduction   = sqlc.arg(unpaid_leave_deduction),
    alpha_unpaid_days        = sqlc.arg(alpha_unpaid_days),
    alpha_deduction          = sqlc.arg(alpha_deduction),
    half_day_hours           = sqlc.arg(half_day_hours),
    half_day_deduction       = sqlc.arg(half_day_deduction),
    attendance_cut_minutes   = sqlc.arg(attendance_cut_minutes),
    attendance_cut_deduction = sqlc.arg(attendance_cut_deduction),
    unused_leave_days        = sqlc.arg(unused_leave_days),
    unused_leave_amount      = sqlc.arg(unused_leave_amount),
    net_pay                  = sqlc.arg(net_pay)
WHERE id = sqlc.arg(id);

-- ── Payroll Line Components ──────────────────────────────────────────────────

-- name: CreatePayrollLineComponent :one
INSERT INTO payroll_line_components (id, payroll_line_id, wage_component_id, name, type, amount)
VALUES (gen_random_uuid(), $1, $2, $3, $4, $5)
RETURNING id, payroll_line_id, wage_component_id, name, type, amount;

-- name: ListPayrollLineComponents :many
SELECT id, payroll_line_id, wage_component_id, name, type, amount
FROM payroll_line_components
WHERE payroll_line_id = $1
ORDER BY type, name;

-- name: UpdatePayrollLineComponentAmount :exec
UPDATE payroll_line_components
SET amount = $1
WHERE id = $2;

-- name: DeletePayrollLineComponents :exec
DELETE FROM payroll_line_components WHERE payroll_line_id = $1;

-- ── Attendance helper: present-on-holiday prefill ────────────────────────────

-- name: CountPresentOnHolidays :one
SELECT COUNT(*)::int AS cnt
FROM attendance_records ar
JOIN public_holidays ph ON ph.date = ar.date
WHERE ar.employee_id = $1
  AND ar.date >= $2 AND ar.date <= $3
  AND ar.status = 'present';

-- name: CountPresentDays :one
-- Number of 'present' attendance days for an employee within [from, to]. Drives
-- per-present-day wage components (amount = per-day rate × present days).
SELECT COUNT(*)::int AS cnt
FROM attendance_records
WHERE employee_id = $1
  AND date >= $2 AND date <= $3
  AND status = 'present';

-- name: SumHalfDayLostMinutes :one
-- Total lost minutes across an employee's half-day corrections in a date range,
-- used to derive the payroll half-day wage deduction (lost hours × hourly rate).
SELECT COALESCE(SUM(half_day_lost_minutes), 0)::bigint AS total
FROM attendance_records
WHERE employee_id = $1 AND date >= $2 AND date <= $3 AND is_half_day = true;

-- name: ListHolidaysWorked :many
SELECT ph.id, ph.date, ph.name
FROM attendance_records ar
JOIN public_holidays ph ON ph.date = ar.date
WHERE ar.employee_id = $1
  AND ar.date >= $2 AND ar.date <= $3
  AND ar.status = 'present'
ORDER BY ph.date;

-- name: GetAttendanceSummaryForMonth :one
SELECT
    COUNT(*) FILTER (WHERE status = 'present')::int AS hadir,
    COUNT(*) FILTER (WHERE status = 'absent')::int  AS absen,
    COUNT(*) FILTER (WHERE is_late)::int             AS terlambat,
    COUNT(*) FILTER (WHERE status = 'leave')::int    AS cuti
FROM attendance_records
WHERE employee_id = $1
  AND date >= $2 AND date <= $3;

-- name: ListActiveEmployeesForPayroll :many
SELECT id, employee_code, full_name, branch_id, position_id
FROM employees
WHERE status = 'active'
ORDER BY full_name;

-- ── Payslip rendering (prompt 09) ────────────────────────────────────────────

-- name: GetPayrollLineForPayslip :one
-- One denormalised row with everything the PDF payslip needs: the line snapshot
-- plus employee identity (name/code/join date), position name, branch name and the
-- period month. Components are fetched separately via ListPayrollLineComponents.
SELECT
    l.id, l.payroll_period_id, l.employee_id,
    l.base_salary, l.daily_rate,
    l.overtime_days, l.public_holiday_days, l.overtime_amount, l.public_holiday_amount,
    l.allowance_total, l.bonus_total, l.component_deduction_total, l.kasbon_deduction,
    l.unpaid_leave_days, l.unpaid_leave_deduction, l.gross_pay, l.net_pay, l.review_note,
    l.overtime_hours, l.overtime_hourly_rate, l.overtime_hourly_amount,
    l.half_day_hours, l.half_day_deduction,
    l.attendance_cut_minutes, l.attendance_cut_deduction,
    l.unused_leave_days, l.unused_leave_amount,
    l.wage_structure_id, l.public_holiday_rate,
    e.full_name AS employee_name, e.employee_code, e.join_date,
    pos.name AS position_name,
    b.name   AS branch_name,
    p.period_month, p.status AS period_status,
    p.start_date AS period_start, p.end_date AS period_end
FROM payroll_lines l
JOIN payroll_periods p ON p.id = l.payroll_period_id
JOIN employees e       ON e.id = l.employee_id
LEFT JOIN positions pos ON pos.id = e.position_id
LEFT JOIN branches  b   ON b.id  = e.branch_id
WHERE l.id = $1;

-- name: GetBonusEligibleLines :many
-- Returns payroll lines for this period where the employee's wage structure
-- has the given bonus wage component, ordered by employee name.
SELECT
    l.id              AS line_id,
    plc.id            AS line_component_id,
    plc.name          AS component_name,
    plc.amount        AS current_amount,
    l.employee_id,
    e.full_name       AS employee_name,
    e.employee_code,
    l.performance_score,
    l.reviewed
FROM payroll_line_components plc
JOIN payroll_lines l  ON l.id  = plc.payroll_line_id
JOIN employees     e  ON e.id  = l.employee_id
WHERE l.payroll_period_id = $1
  AND plc.wage_component_id = $2
  AND plc.type = 'bonus'
ORDER BY e.full_name;

-- name: UpdatePayrollLineTotals :exec
-- Updates bonus_total, gross_pay, and net_pay on a line without touching
-- the reviewed flag — used after a bulk bonus distribution.
UPDATE payroll_lines
SET bonus_total = $1,
    gross_pay   = $2,
    net_pay     = $3
WHERE id = $4;

-- name: ListLineKasbonNumbers :many
-- Kasbon numbers whose installments were deducted on this payroll line. Populated
-- only after the period is closed (installments are marked deducted at close), so a
-- payslip may legitimately show none and fall back to a generic "Kasbon" label.
SELECT DISTINCT k.kasbon_number
FROM kasbon_installments ki
JOIN kasbons k ON k.id = ki.kasbon_id
WHERE ki.payroll_line_id = $1
ORDER BY k.kasbon_number;

-- name: ListPayrollBranchPostingTotals :many
-- Per-branch figures the ledger posting needs. kasbon is split out because it is
-- not an expense: it clears the employee receivable created when the advance was
-- disbursed. Employees with no branch fall into a single NULL group.
SELECT e.branch_id, b.name AS branch_name,
       COALESCE(SUM(l.gross_pay), 0)::bigint         AS total_gross,
       COALESCE(SUM(l.net_pay), 0)::bigint           AS total_net,
       COALESCE(SUM(l.kasbon_deduction), 0)::bigint  AS total_kasbon
FROM payroll_lines l
JOIN employees e ON e.id = l.employee_id
LEFT JOIN branches b ON b.id = e.branch_id
WHERE l.payroll_period_id = $1
GROUP BY e.branch_id, b.name
ORDER BY b.name NULLS LAST;

-- name: UpsertPayrollPosting :exec
INSERT INTO payroll_postings (period_id, status, queued_at)
VALUES ($1, 'pending', now())
ON CONFLICT (period_id) DO UPDATE
SET status = 'pending', last_error = '', queued_at = now()
WHERE payroll_postings.status <> 'posted';

-- name: GetPayrollPosting :one
SELECT period_id, status, attempts, last_error, journal_entry_id, queued_at, posted_at
FROM payroll_postings WHERE period_id = $1;

-- name: MarkPayrollPostingAttempt :exec
UPDATE payroll_postings SET attempts = attempts + 1 WHERE period_id = $1;

-- name: MarkPayrollPostingPosted :exec
UPDATE payroll_postings
SET status = 'posted', last_error = '', journal_entry_id = $2, posted_at = now()
WHERE period_id = $1;

-- name: MarkPayrollPostingFailed :exec
UPDATE payroll_postings SET status = 'failed', last_error = $2 WHERE period_id = $1;

-- name: ListUnpostedPayrollPostings :many
-- The sweep's working set. attempts is capped by the caller so a permanently
-- broken period (e.g. a deleted account) stops burning retries.
SELECT period_id, status, attempts, last_error, journal_entry_id, queued_at, posted_at
FROM payroll_postings
WHERE status <> 'posted' AND attempts < sqlc.arg(max_attempts)
ORDER BY queued_at;

-- name: ListAttendanceCutDays :many
-- Present days in [from, to] that carry a late / early-leave / half-day flag, with
-- the paid length of the shift rostered that day (segments minus the unpaid break;
-- 0 when no shift was rostered, so the caller falls back to branch hours). The
-- late / early minutes are the ones frozen at punch time, so the cut agrees with
-- what the attendance page shows.
SELECT ar.date, ar.check_in, ar.check_out,
       ar.is_late, ar.late_minutes, ar.is_early_leave, ar.early_leave_minutes, ar.is_half_day,
       sd.code AS shift_code,
       COALESCE((EXTRACT(EPOCH FROM (sd.end1 - sd.start1)) / 60
          + COALESCE(EXTRACT(EPOCH FROM (sd.end2 - sd.start2)) / 60, 0)
          - sd.break_minutes)::int, 0)::int AS shift_paid_minutes
FROM attendance_records ar
LEFT JOIN shift_assignments sa ON sa.employee_id = ar.employee_id AND sa.date = ar.date
LEFT JOIN shift_definitions sd ON sd.id = COALESCE(ar.served_shift_id, sa.shift_id)
WHERE ar.employee_id = $1 AND ar.date >= $2 AND ar.date <= $3
  AND ar.status = 'present'
  AND (ar.is_late OR ar.is_early_leave OR ar.is_half_day)
ORDER BY ar.date;

-- name: SetPayrollLineUnusedLeave :exec
-- Allowance days not taken, paid out at the daily wage (part of gross pay).
UPDATE payroll_lines
SET unused_leave_days = sqlc.arg(unused_leave_days), unused_leave_amount = sqlc.arg(unused_leave_amount)
WHERE id = sqlc.arg(id);

-- name: SetPayrollLineCuts :one
-- The cuts in force after a reviewer override, with the net pay they give.
UPDATE payroll_lines
SET kasbon_deduction         = sqlc.arg(kasbon_deduction),
    unpaid_leave_deduction   = sqlc.arg(unpaid_leave_deduction),
    half_day_deduction       = sqlc.arg(half_day_deduction),
    attendance_cut_deduction = sqlc.arg(attendance_cut_deduction),
    net_pay                  = sqlc.arg(net_pay)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: ListPayrollLineAdjustments :many
SELECT a.*, COALESCE(u.username, '')::text AS updated_by_name
FROM payroll_line_adjustments a
LEFT JOIN users u ON u.id = a.updated_by
WHERE a.payroll_line_id = $1
ORDER BY a.kind;

-- name: ListPayrollLineAdjustmentsForPeriod :many
SELECT a.*
FROM payroll_line_adjustments a
JOIN payroll_lines l ON l.id = a.payroll_line_id
WHERE l.payroll_period_id = $1;

-- name: UpsertPayrollLineAdjustment :one
INSERT INTO payroll_line_adjustments (payroll_line_id, kind, calculated_amount, amount, note, updated_by, updated_at)
VALUES (sqlc.arg(payroll_line_id), sqlc.arg(kind), sqlc.arg(calculated_amount), sqlc.arg(amount), sqlc.arg(note), sqlc.narg(updated_by), now())
ON CONFLICT (payroll_line_id, kind) DO UPDATE
SET calculated_amount = EXCLUDED.calculated_amount,
    amount            = EXCLUDED.amount,
    note              = EXCLUDED.note,
    updated_by        = EXCLUDED.updated_by,
    updated_at        = now()
RETURNING *;

-- name: UpdatePayrollLineAdjustmentCalculated :exec
-- "Perbarui Potongan" re-derived the cut; the override stays in force.
UPDATE payroll_line_adjustments
SET calculated_amount = sqlc.arg(calculated_amount)
WHERE payroll_line_id = sqlc.arg(payroll_line_id) AND kind = sqlc.arg(kind);

-- name: DeletePayrollLineAdjustment :exec
DELETE FROM payroll_line_adjustments
WHERE payroll_line_id = sqlc.arg(payroll_line_id) AND kind = sqlc.arg(kind);

-- name: ListOpenPayrollLinesForEmployee :many
-- The employee's lines in periods not yet closed: the ones a kasbon change
-- must reach (closed lines keep what they deducted).
SELECT l.*, p.period_month, p.start_date AS period_start, p.end_date AS period_end
FROM payroll_lines l
JOIN payroll_periods p ON p.id = l.payroll_period_id
WHERE l.employee_id = $1 AND p.status = 'open';

-- name: SetPayrollLineOvertimeRequestHours :exec
-- The approved overtime-request total a freshly generated line was seeded from.
UPDATE payroll_lines
SET overtime_request_hours = sqlc.arg(overtime_request_hours)
WHERE id = sqlc.arg(id);

-- name: UpdatePayrollLineOvertime :exec
-- Overtime re-priced on an open line (service.ResyncOvertimeOnOpenLines): the
-- synced hours, the request total they follow, the amounts and the totals.
UPDATE payroll_lines
SET overtime_hours         = sqlc.arg(overtime_hours),
    overtime_request_hours = sqlc.arg(overtime_request_hours),
    overtime_amount        = sqlc.arg(overtime_amount),
    overtime_hourly_amount = sqlc.arg(overtime_hourly_amount),
    gross_pay              = sqlc.arg(gross_pay),
    net_pay                = sqlc.arg(net_pay)
WHERE id = sqlc.arg(id);
