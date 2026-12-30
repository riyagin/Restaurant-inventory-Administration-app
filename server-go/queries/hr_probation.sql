-- Masa percobaan: daily cash pay and the tracking page (migration 099).

-- name: GetEmployeeProbationWindow :one
-- The employee's probation days (join date → last day of probation). A NULL
-- probation_end_date means the employee was never on probation.
SELECT join_date, probation_end_date, employment_type FROM employees WHERE id = $1;

-- name: ClampProbationEnd :exec
-- Becoming tetap ends probation the day before the effective date — earlier
-- than scheduled, or later when the decision was overdue (those days were
-- still paid daily).
UPDATE employees
SET probation_end_date = sqlc.arg(last_day)::date
WHERE id = sqlc.arg(id) AND probation_end_date IS NOT NULL;

-- name: CreateProbationPayment :one
INSERT INTO probation_daily_payments (employee_id, branch_id, pay_date, amount, daily_rate, note, paid_by)
VALUES (sqlc.arg(employee_id), sqlc.arg(branch_id), sqlc.arg(pay_date), sqlc.arg(amount),
        sqlc.arg(daily_rate), sqlc.arg(note), sqlc.narg(paid_by))
RETURNING *;

-- name: SetProbationPaymentJournal :exec
UPDATE probation_daily_payments SET journal_entry_id = sqlc.arg(journal_entry_id) WHERE id = sqlc.arg(id);

-- name: GetProbationPayment :one
SELECT * FROM probation_daily_payments WHERE id = $1;

-- name: CancelProbationPayment :exec
UPDATE probation_daily_payments
SET status = 'cancelled', cancelled_by = sqlc.narg(cancelled_by), cancelled_at = now(),
    cancel_reason = sqlc.arg(cancel_reason)
WHERE id = sqlc.arg(id) AND status = 'paid';

-- name: ProbationPaymentExists :one
SELECT EXISTS (
  SELECT 1 FROM probation_daily_payments
  WHERE employee_id = $1 AND pay_date = $2 AND status = 'paid'
)::bool;

-- name: ListProbationPayments :many
SELECT pp.id, pp.employee_id, pp.branch_id, pp.pay_date, pp.amount, pp.daily_rate, pp.note,
       pp.status, pp.created_at, pp.cancelled_at, pp.cancel_reason,
       e.full_name AS employee_name, e.employee_code,
       b.name AS branch_name,
       COALESCE(u.username, '')::text AS paid_by_name,
       COALESCE(ar.status, '')::text AS attendance_status
FROM probation_daily_payments pp
JOIN employees e ON e.id = pp.employee_id
JOIN branches  b ON b.id = pp.branch_id
LEFT JOIN users u ON u.id = pp.paid_by
LEFT JOIN attendance_records ar ON ar.employee_id = pp.employee_id AND ar.date = pp.pay_date
WHERE (sqlc.narg('employee_id')::uuid IS NULL OR pp.employee_id = sqlc.narg('employee_id'))
  AND (sqlc.narg('branch_id')::uuid IS NULL OR pp.branch_id = sqlc.narg('branch_id'))
  AND (sqlc.narg('from_date')::date IS NULL OR pp.pay_date >= sqlc.narg('from_date'))
  AND (sqlc.narg('to_date')::date IS NULL OR pp.pay_date <= sqlc.narg('to_date'))
  AND (sqlc.arg('include_cancelled')::bool OR pp.status = 'paid')
ORDER BY pp.pay_date DESC, e.full_name
LIMIT 500;

-- name: ListProbationTracking :many
-- Every active employee still on probation, with their attendance and cash pay
-- during probation (join date → the earlier of today and the probation end).
SELECT
    e.id, e.employee_code, e.full_name, e.join_date, e.contract_end_date AS probation_end_date,
    COALESCE(e.photo_path, '')::text AS photo_path,
    COALESCE((SELECT fp.photo_path FROM employee_face_photos fp WHERE fp.employee_id = e.id
              ORDER BY fp.captured_at DESC, fp.created_at DESC LIMIT 1), '')::text AS face_photo_path,
    e.position_id, p.name AS position_name,
    e.branch_id, b.name AS branch_name,
    COALESCE(d.name, '')::text AS division_name,
    COALESCE((SELECT ws.daily_rate FROM wage_structures ws
              WHERE ws.employee_id = e.id AND ws.effective_date <= sqlc.arg(today)::date
                AND (ws.end_date IS NULL OR ws.end_date >= sqlc.arg(today)::date)
              ORDER BY ws.effective_date DESC LIMIT 1), 0)::bigint AS daily_rate,
    (SELECT COUNT(*) FROM attendance_records ar WHERE ar.employee_id = e.id
       AND ar.date >= e.join_date AND ar.date <= LEAST(e.contract_end_date, sqlc.arg(today)::date)
       AND ar.status = 'present')::int AS present_days,
    (SELECT COUNT(*) FROM attendance_records ar WHERE ar.employee_id = e.id
       AND ar.date >= e.join_date AND ar.date <= LEAST(e.contract_end_date, sqlc.arg(today)::date)
       AND ar.status = 'absent')::int AS absent_days,
    (SELECT COUNT(*) FROM attendance_records ar WHERE ar.employee_id = e.id
       AND ar.date >= e.join_date AND ar.date <= LEAST(e.contract_end_date, sqlc.arg(today)::date)
       AND ar.status = 'leave')::int AS leave_days,
    (SELECT COUNT(*) FROM attendance_records ar WHERE ar.employee_id = e.id
       AND ar.date >= e.join_date AND ar.date <= LEAST(e.contract_end_date, sqlc.arg(today)::date)
       AND ar.status = 'present' AND ar.is_late)::int AS late_days,
    (SELECT COUNT(*) FROM probation_daily_payments pp
       WHERE pp.employee_id = e.id AND pp.status = 'paid')::int AS paid_days,
    (SELECT COALESCE(SUM(pp.amount), 0) FROM probation_daily_payments pp
       WHERE pp.employee_id = e.id AND pp.status = 'paid')::bigint AS paid_total,
    COALESCE((SELECT MAX(pp.pay_date) FROM probation_daily_payments pp
       WHERE pp.employee_id = e.id AND pp.status = 'paid'), '0001-01-01'::date)::date AS last_paid_date,
    -- Days present but not yet paid: the cash still owed.
    (SELECT COUNT(*) FROM attendance_records ar WHERE ar.employee_id = e.id
       AND ar.date >= e.join_date AND ar.date <= LEAST(e.contract_end_date, sqlc.arg(today)::date)
       AND ar.status = 'present'
       AND NOT EXISTS (SELECT 1 FROM probation_daily_payments pp
                       WHERE pp.employee_id = e.id AND pp.pay_date = ar.date AND pp.status = 'paid'))::int AS unpaid_present_days,
    COALESCE((SELECT ar.status FROM attendance_records ar
              WHERE ar.employee_id = e.id AND ar.date = sqlc.arg(today)::date), '')::text AS today_status,
    EXISTS (SELECT 1 FROM probation_daily_payments pp
            WHERE pp.employee_id = e.id AND pp.pay_date = sqlc.arg(today)::date AND pp.status = 'paid')::bool AS paid_today
FROM employees e
JOIN positions p ON p.id = e.position_id
JOIN branches  b ON b.id = e.branch_id
LEFT JOIN divisions d ON d.id = e.division_id
WHERE e.status = 'active' AND e.employment_type = 'probation'
  AND (sqlc.narg('branch_id')::uuid IS NULL OR e.branch_id = sqlc.narg('branch_id'))
ORDER BY e.contract_end_date ASC NULLS LAST, e.full_name;

-- name: ListProbationEndedRecently :many
-- Employees whose probation ended in the last N days and who have moved on
-- (tetap / kontrak / resigned), for the "recently finished" list.
SELECT e.id, e.employee_code, e.full_name, e.join_date, e.probation_end_date::date AS probation_end_date,
       e.employment_type, e.status, b.name AS branch_name, p.name AS position_name,
       (SELECT COALESCE(SUM(pp.amount), 0) FROM probation_daily_payments pp
          WHERE pp.employee_id = e.id AND pp.status = 'paid')::bigint AS paid_total
FROM employees e
JOIN positions p ON p.id = e.position_id
JOIN branches  b ON b.id = e.branch_id
WHERE e.employment_type <> 'probation'
  AND e.probation_end_date IS NOT NULL
  AND e.probation_end_date >= sqlc.arg(since)::date
ORDER BY e.probation_end_date DESC
LIMIT 50;

-- name: SetPayrollLineProbation :exec
UPDATE payroll_lines SET probation_days = sqlc.arg(probation_days) WHERE id = sqlc.arg(id);
