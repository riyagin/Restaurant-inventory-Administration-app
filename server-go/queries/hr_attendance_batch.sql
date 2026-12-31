-- ── Batch (periodic fingerprint import) branches, migration 102 ──────────────

-- name: ListBranchAttendanceModes :many
SELECT id, name, attendance_mode, attendance_data_through
FROM branches
ORDER BY name;

-- name: GetBranchAttendanceMode :one
SELECT id, name, attendance_mode, attendance_data_through
FROM branches
WHERE id = $1;

-- name: SetBranchAttendanceMode :exec
UPDATE branches
SET attendance_mode = sqlc.arg(attendance_mode),
    attendance_data_through = sqlc.narg(data_through)
WHERE id = sqlc.arg(id);

-- name: AdvanceBranchDataThrough :exec
-- Only moves forward: re-importing an older file never re-opens judged days.
UPDATE branches
SET attendance_data_through = GREATEST(COALESCE(attendance_data_through, sqlc.arg(data_through)::date), sqlc.arg(data_through)::date)
WHERE id = sqlc.arg(id) AND attendance_mode = 'batch';

-- name: ListBatchAttendanceEmployees :many
-- Every employee of a batch branch with the date their data is complete through
-- (NULL = no import yet, so no day is judged).
SELECT e.id AS employee_id, e.branch_id, b.attendance_data_through
FROM employees e
JOIN branches b ON b.id = e.branch_id
WHERE b.attendance_mode = 'batch';

-- name: DeletePendingBatchAbsences :execrows
-- Alpa rows the nightly job wrote on days a batch branch has no data for yet.
-- Only automatic ones: no punch, no manual slot, not backfilled, unreferenced.
-- Run after the range's auto violations are gone.
DELETE FROM attendance_records ar
USING employees e, branches b
WHERE e.id = ar.employee_id
  AND b.id = e.branch_id
  AND b.attendance_mode = 'batch'
  AND (b.attendance_data_through IS NULL OR ar.date > b.attendance_data_through)
  AND ar.status = 'absent'
  AND ar.date >= sqlc.arg(from_date) AND ar.date <= sqlc.arg(to_date)
  AND ar.check_in IS NULL AND ar.check_out IS NULL
  AND ar.check_in_source IS NULL AND ar.check_out_source IS NULL
  AND NOT ar.is_backfill
  AND NOT EXISTS (SELECT 1 FROM performance_violations v WHERE v.attendance_record_id = ar.id);
