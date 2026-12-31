-- ── Performance policies ────────────────────────────────────────────────────

-- name: ListPerformancePolicies :many
SELECT id, name, rule_type, threshold_minutes, points, max_occurrences_per_month, is_active, created_at
FROM performance_policies
ORDER BY rule_type, threshold_minutes NULLS FIRST, name;

-- name: ListActivePerformancePoliciesByRule :many
SELECT id, name, rule_type, threshold_minutes, points, max_occurrences_per_month, is_active, created_at
FROM performance_policies
WHERE is_active = true AND rule_type = $1
ORDER BY threshold_minutes NULLS FIRST;

-- name: GetPerformancePolicyByID :one
SELECT id, name, rule_type, threshold_minutes, points, max_occurrences_per_month, is_active, created_at
FROM performance_policies
WHERE id = $1;

-- name: CreatePerformancePolicy :one
INSERT INTO performance_policies (id, name, rule_type, threshold_minutes, points, max_occurrences_per_month, is_active)
VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6)
RETURNING id, name, rule_type, threshold_minutes, points, max_occurrences_per_month, is_active, created_at;

-- name: UpdatePerformancePolicy :one
UPDATE performance_policies
SET name = $1, rule_type = $2, threshold_minutes = $3, points = $4,
    max_occurrences_per_month = $5, is_active = $6
WHERE id = $7
RETURNING id, name, rule_type, threshold_minutes, points, max_occurrences_per_month, is_active, created_at;

-- name: SetPerformancePolicyActive :one
UPDATE performance_policies
SET is_active = $1
WHERE id = $2
RETURNING id, name, rule_type, threshold_minutes, points, max_occurrences_per_month, is_active, created_at;

-- name: DeletePerformancePolicy :exec
DELETE FROM performance_policies WHERE id = $1;

-- name: CountPolicyViolations :one
SELECT COUNT(*) FROM performance_violations WHERE policy_id = $1;

-- ── Performance violations ──────────────────────────────────────────────────

-- name: InsertAutoViolation :exec
INSERT INTO performance_violations (id, employee_id, policy_id, attendance_record_id, date, points, source, note)
VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, 'auto', $6)
ON CONFLICT (policy_id, attendance_record_id) DO NOTHING;

-- name: InsertManualViolation :one
INSERT INTO performance_violations (id, employee_id, policy_id, attendance_record_id, date, points, source, note, created_by)
VALUES (gen_random_uuid(), $1, $2, NULL, $3, $4, 'manual', $5, $6)
RETURNING id, employee_id, policy_id, attendance_record_id, date, points, source, note, created_by, created_at;

-- name: GetViolationByID :one
SELECT id, employee_id, policy_id, attendance_record_id, date, points, source, note, created_by, created_at
FROM performance_violations
WHERE id = $1;

-- name: DeleteViolation :exec
DELETE FROM performance_violations WHERE id = $1;

-- name: DeleteAutoViolationsByRecord :exec
DELETE FROM performance_violations
WHERE attendance_record_id = $1 AND source = 'auto';

-- name: DeleteAutoViolationsForRange :exec
DELETE FROM performance_violations
WHERE source = 'auto'
  AND date >= sqlc.arg(from_date)
  AND date <= sqlc.arg(to_date);

-- name: CountPolicyOccurrencesInPeriod :one
-- Violations of one policy in the employee's points period [from_date, to_date)
-- (the payroll period: cut-off+1 of M-1 → cut-off of M, service.PointPeriodRange).
SELECT COUNT(*)
FROM performance_violations
WHERE policy_id = sqlc.arg(policy_id)
  AND employee_id = sqlc.arg(employee_id)
  AND date >= sqlc.arg(from_date)
  AND date < sqlc.arg(to_date);

-- name: CountAbsentDaysBeforeInPeriod :one
-- Number of 'absent' attendance days the employee already has in the points
-- period, strictly before `before_date`. Used to apply the absence grace: the
-- first N absent days of each period carry no performance violation.
SELECT COUNT(*)
FROM attendance_records
WHERE employee_id = sqlc.arg(employee_id)
  AND status = 'absent'
  AND date >= sqlc.arg(period_start)
  AND date < sqlc.arg(before_date);

-- name: CountConsecutiveAbsentDays :one
-- Length of the run of consecutive 'absent' attendance records ending on $2
-- (inclusive). Attendance records are the unit of "consecutive", so days with no
-- record and days the branch was closed ('closed', legacy 'holiday') do not break
-- a streak. Returns 0 when the record on $2 is not 'absent'.
SELECT COUNT(*)
FROM (
  SELECT SUM(CASE WHEN status <> 'absent' THEN 1 ELSE 0 END)
           OVER (ORDER BY date DESC ROWS UNBOUNDED PRECEDING) AS non_absent_seen
  FROM attendance_records
  WHERE employee_id = $1 AND date <= $2 AND status NOT IN ('closed', 'holiday')
) t
WHERE non_absent_seen = 0;

-- name: SumViolationPointsInPeriod :one
SELECT COALESCE(SUM(points), 0)::int AS total
FROM performance_violations
WHERE employee_id = sqlc.arg(employee_id)
  AND date >= sqlc.arg(from_date)
  AND date < sqlc.arg(to_date);

-- name: ListViolationsForEmployeePeriod :many
-- Each deduction with the attendance day it was charged for, as that day stands
-- now. still_applies = false marks an automatic deduction the current record no
-- longer supports (e.g. an absence penalty on a day since imported as present):
-- it was written by an earlier evaluation and is stale until re-evaluated.
SELECT v.id, v.employee_id, v.policy_id, v.attendance_record_id, v.date, v.points,
       v.source, v.note, v.created_by, v.created_at,
       p.name AS policy_name, p.rule_type AS rule_type,
       COALESCE(ar.status, '')::text AS attendance_status,
       COALESCE(ar.late_minutes, 0)::int AS late_minutes,
       COALESCE(ar.early_leave_minutes, 0)::int AS early_leave_minutes,
       (CASE
          WHEN v.source <> 'auto' THEN true
          WHEN ar.id IS NULL THEN false
          WHEN p.rule_type IN ('absent_no_leave', 'consecutive_absent') THEN ar.status = 'absent'
          WHEN p.rule_type = 'late' THEN ar.is_late AND NOT ar.is_half_day
          WHEN p.rule_type = 'early_leave' THEN ar.is_early_leave AND NOT ar.is_half_day
          WHEN p.rule_type = 'missing_checkout' THEN ar.is_missing_checkout
          WHEN p.rule_type = 'missing_checkin' THEN ar.is_missing_checkin
          WHEN p.rule_type = 'no_punch' THEN ar.is_no_punch
          WHEN p.rule_type IN ('half_day_late', 'half_day_early') THEN ar.is_half_day
          WHEN p.rule_type IN ('unpaid_leave', 'sick_no_note') THEN ar.status = 'leave'
          ELSE true
        END)::boolean AS still_applies
FROM performance_violations v
LEFT JOIN performance_policies p ON p.id = v.policy_id
LEFT JOIN attendance_records ar ON ar.id = v.attendance_record_id
WHERE v.employee_id = sqlc.arg(employee_id)
  AND v.date >= sqlc.arg(from_date)
  AND v.date < sqlc.arg(to_date)
ORDER BY v.date, v.created_at;

-- name: CountAttendanceByStatusInPeriod :many
-- The employee's attendance days in the points period, per status — shown beside
-- the deductions so a score can be read against the days it was judged on.
SELECT status, COUNT(*)::int AS days
FROM attendance_records
WHERE employee_id = sqlc.arg(employee_id)
  AND date >= sqlc.arg(from_date)
  AND date < sqlc.arg(to_date)
GROUP BY status;

-- name: ListEmployeesWithAutoViolationsInRange :many
SELECT DISTINCT employee_id
FROM performance_violations
WHERE source = 'auto'
  AND date >= sqlc.arg(from_date)
  AND date <= sqlc.arg(to_date);

-- ── Finalized attendance records for a date (engine input) ──────────────────

-- name: ListAttendanceRecordsForDate :many
SELECT * FROM attendance_records
WHERE date = $1;

-- ── Performance scores ──────────────────────────────────────────────────────

-- name: UpsertPerformanceScore :one
INSERT INTO performance_scores (id, employee_id, period_month, score)
VALUES (gen_random_uuid(), $1, $2, $3)
ON CONFLICT (employee_id, period_month) DO UPDATE SET score = EXCLUDED.score
RETURNING id, employee_id, period_month, score;

-- name: GetPerformanceScore :one
SELECT id, employee_id, period_month, score
FROM performance_scores
WHERE employee_id = $1 AND period_month = $2;

-- ── Score overrides (migration 096, superuser backfill) ─────────────────────

-- name: GetPerformanceScoreOverride :one
SELECT employee_id, period_month, score, note, set_by, set_at
FROM performance_score_overrides
WHERE employee_id = $1 AND period_month = $2;

-- name: UpsertPerformanceScoreOverride :exec
INSERT INTO performance_score_overrides (employee_id, period_month, score, note, set_by, set_at)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (employee_id, period_month) DO UPDATE
SET score = EXCLUDED.score, note = EXCLUDED.note, set_by = EXCLUDED.set_by, set_at = now();

-- name: DeletePerformanceScoreOverride :exec
DELETE FROM performance_score_overrides
WHERE employee_id = $1 AND period_month = $2;
