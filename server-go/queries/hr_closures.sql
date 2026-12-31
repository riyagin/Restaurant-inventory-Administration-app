-- ── Hari tutup cabang (migration 107) ───────────────────────────────────────
-- A closure with branch_id NULL closes every branch that day.

-- name: ListBranchClosuresInRange :many
SELECT c.id, c.branch_id, c.date, c.reason, c.created_at,
       COALESCE(b.name, '')::text AS branch_name,
       COALESCE(u.username, '')::text AS created_by_name
FROM branch_closures c
LEFT JOIN branches b ON b.id = c.branch_id
LEFT JOIN users u ON u.id = c.created_by
WHERE c.date >= sqlc.arg(from_date) AND c.date <= sqlc.arg(to_date)
ORDER BY c.date, b.name NULLS FIRST;

-- name: CreateBranchClosure :one
INSERT INTO branch_closures (branch_id, date, reason, created_by)
VALUES (sqlc.narg(branch_id), sqlc.arg(date), sqlc.arg(reason), sqlc.narg(created_by))
RETURNING *;

-- name: GetBranchClosure :one
SELECT * FROM branch_closures WHERE id = $1;

-- name: DeleteBranchClosure :exec
DELETE FROM branch_closures WHERE id = $1;

-- name: ListClosedBranchesOnDate :many
-- The closures of one day: a NULL branch_id means every branch.
SELECT branch_id FROM branch_closures WHERE date = $1;

-- name: ListClosedDatesForBranch :many
-- Days in [from, to] the branch is closed (its own closures and company-wide ones).
SELECT DISTINCT date
FROM branch_closures
WHERE date >= sqlc.arg(from_date) AND date <= sqlc.arg(to_date)
  AND (branch_id IS NULL OR branch_id = sqlc.narg(branch_id));

-- name: InsertClosedRecord :exec
INSERT INTO attendance_records (id, employee_id, date, status)
VALUES (gen_random_uuid(), $1, $2, 'closed')
ON CONFLICT (employee_id, date) DO NOTHING;

-- name: DeleteStaleClosedRecords :execrows
-- 'closed' days whose branch is no longer closed on that date (the closure was
-- removed, or the employee moved branch). Only punch-less rows nothing
-- references; the caller then reconciles the day, so they become Alpa.
DELETE FROM attendance_records ar
USING employees e
WHERE e.id = ar.employee_id
  AND ar.date = sqlc.arg(date)
  AND ar.status = 'closed'
  AND ar.check_in IS NULL AND ar.check_out IS NULL
  AND NOT EXISTS (SELECT 1 FROM branch_closures bc
                  WHERE bc.date = ar.date AND (bc.branch_id IS NULL OR bc.branch_id = e.branch_id))
  AND NOT EXISTS (SELECT 1 FROM performance_violations v WHERE v.attendance_record_id = ar.id);

-- name: MarkClosedAbsences :execrows
-- Automatic Alpa days written before the closure was set become 'closed'. A
-- day a person set by hand (manual slots) or painted in Data Historis is kept.
UPDATE attendance_records ar
SET status = 'closed', is_no_punch = false, is_missing_checkin = false, is_missing_checkout = false
FROM employees e
WHERE e.id = ar.employee_id
  AND ar.date = sqlc.arg(date)
  AND ar.status = 'absent'
  AND ar.check_in IS NULL AND ar.check_out IS NULL
  AND ar.check_in_source IS NULL AND ar.check_out_source IS NULL
  AND NOT ar.is_backfill
  AND EXISTS (SELECT 1 FROM branch_closures bc
              WHERE bc.date = ar.date AND (bc.branch_id IS NULL OR bc.branch_id = e.branch_id));
