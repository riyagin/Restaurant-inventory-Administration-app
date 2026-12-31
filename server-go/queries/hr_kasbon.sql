-- ── Kasbons ──────────────────────────────────────────────────────────────────

-- name: GetMaxKasbonSeqForYear :one
SELECT COALESCE(MAX(CAST(SUBSTRING(kasbon_number FROM 10) AS INTEGER)), 0)::int AS max_seq
FROM kasbons
WHERE kasbon_number ~ ('^KSB-' || $1::text || '-[0-9]+$');

-- name: CreateKasbon :one
INSERT INTO kasbons (
    id, kasbon_number, employee_id, amount, details, sending_method,
    fund_source_account_id, request_date, resolution_month, status, created_by
)
VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, 'pending', $9)
RETURNING *;

-- name: GetKasbonByID :one
SELECT * FROM kasbons
WHERE id = $1;

-- name: UpdateKasbon :one
UPDATE kasbons
SET amount = $1, details = $2, sending_method = $3, fund_source_account_id = $4,
    resolution_month = $5
WHERE id = $6
RETURNING *;

-- name: ApproveKasbon :one
UPDATE kasbons
SET status = 'approved', approved_by = $1, approved_at = now(), approval_note = $2
WHERE id = $3
RETURNING *;

-- name: RejectKasbon :one
UPDATE kasbons
SET status = 'rejected', approved_by = $1, approved_at = now(), approval_note = $2
WHERE id = $3
RETURNING *;

-- name: SetKasbonCancelled :one
UPDATE kasbons
SET status = 'cancelled'
WHERE id = $1
RETURNING *;

-- name: SetKasbonProcessed :one
UPDATE kasbons
SET status = 'processed', processed_by = $1, processed_at = now(),
    evidence_photo_path = $2
WHERE id = $3
RETURNING *;

-- name: SetKasbonResolved :exec
UPDATE kasbons
SET status = 'resolved'
WHERE id = $1;

-- name: ListKasbons :many
SELECT k.id, k.kasbon_number, k.employee_id, k.amount, k.details, k.sending_method,
       k.fund_source_account_id, k.request_date, k.resolution_month, k.status,
       k.approved_by, k.approved_at, k.approval_note, k.processed_by, k.processed_at,
       k.evidence_photo_path, k.created_by, k.created_at,
       e.full_name AS employee_name, e.employee_code,
       e.photo_path AS employee_photo_path,
       COALESCE((SELECT fp.photo_path FROM employee_face_photos fp WHERE fp.employee_id = e.id ORDER BY fp.captured_at DESC, fp.created_at DESC LIMIT 1), '')::text AS employee_face_photo_path,
       a.name AS fund_source_name
FROM kasbons k
JOIN employees e ON e.id = k.employee_id
JOIN accounts a ON a.id = k.fund_source_account_id
WHERE (sqlc.arg(status)::text = '' OR k.status = sqlc.arg(status))
  AND (sqlc.arg(employee_id)::uuid IS NULL OR k.employee_id = sqlc.arg(employee_id))
  AND (sqlc.arg(q)::text = '' OR lower(e.full_name) LIKE '%' || lower(sqlc.arg(q)) || '%'
       OR lower(e.employee_code) LIKE '%' || lower(sqlc.arg(q)) || '%'
       OR lower(k.kasbon_number) LIKE '%' || lower(sqlc.arg(q)) || '%')
  AND (sqlc.arg(branch_id)::uuid IS NULL OR e.branch_id = sqlc.arg(branch_id))
ORDER BY k.created_at DESC;

-- name: ListKasbonOutstanding :many
-- What each employee still owes on kasbon that has been paid out: the
-- disbursed amount of every processed (not yet resolved) kasbon minus the
-- installments already deducted from payroll.
SELECT e.id AS employee_id, e.full_name AS employee_name, e.employee_code,
       COUNT(k.id)::int AS kasbon_count,
       SUM(k.amount)::bigint AS disbursed,
       SUM(k.amount - COALESCE(paid.amount, 0))::bigint AS outstanding,
       MAX(k.resolution_month)::date AS last_due_month
FROM kasbons k
JOIN employees e ON e.id = k.employee_id
LEFT JOIN (
    SELECT kasbon_id, SUM(amount)::bigint AS amount
    FROM kasbon_installments
    WHERE status = 'deducted'
    GROUP BY kasbon_id
) paid ON paid.kasbon_id = k.id
WHERE k.status = 'processed'
  AND (sqlc.narg(branch_id)::uuid IS NULL OR e.branch_id = sqlc.narg(branch_id))
GROUP BY e.id, e.full_name, e.employee_code
HAVING SUM(k.amount - COALESCE(paid.amount, 0)) > 0
ORDER BY outstanding DESC, e.full_name;

-- name: GetLastResolvedKasbon :one
SELECT id, kasbon_number, amount, request_date, resolution_month, processed_at
FROM kasbons
WHERE employee_id = $1 AND status = 'resolved'
ORDER BY COALESCE(processed_at, created_at) DESC
LIMIT 1;

-- ── Kasbon Installments ──────────────────────────────────────────────────────

-- name: CreateKasbonInstallment :one
INSERT INTO kasbon_installments (id, kasbon_id, due_month, amount, status)
VALUES (gen_random_uuid(), $1, $2, $3, 'pending')
RETURNING id, kasbon_id, due_month, amount, payroll_line_id, status;

-- name: DeleteKasbonInstallments :exec
DELETE FROM kasbon_installments WHERE kasbon_id = $1;

-- name: ListKasbonInstallments :many
SELECT id, kasbon_id, due_month, amount, payroll_line_id, status
FROM kasbon_installments
WHERE kasbon_id = $1
ORDER BY due_month;

-- name: ListPendingInstallmentsForEmployee :many
SELECT ki.id, ki.kasbon_id, ki.due_month, ki.amount, ki.payroll_line_id, ki.status
FROM kasbon_installments ki
JOIN kasbons k ON k.id = ki.kasbon_id
WHERE k.employee_id = $1
  AND k.status = 'processed'
  AND ki.status = 'pending'
  AND ki.due_month <= $2
ORDER BY ki.due_month;

-- name: MarkKasbonInstallmentDeducted :exec
UPDATE kasbon_installments
SET status = 'deducted', payroll_line_id = $1
WHERE id = $2;

-- name: CountPendingInstallments :one
SELECT COUNT(*) FROM kasbon_installments
WHERE kasbon_id = $1 AND status = 'pending';

-- name: CountInstallments :one
SELECT COUNT(*) FROM kasbon_installments
WHERE kasbon_id = $1;

-- name: ListFuturePendingInstallmentsForEmployee :many
-- Pending installments of processed kasbons due after the month, in due order:
-- where a kasbon cut larger than this month's installments is taken from.
SELECT ki.id, ki.kasbon_id, ki.due_month, ki.amount, ki.payroll_line_id, ki.status
FROM kasbon_installments ki
JOIN kasbons k ON k.id = ki.kasbon_id
WHERE k.employee_id = sqlc.arg(employee_id)
  AND k.status = 'processed'
  AND ki.status = 'pending'
  AND ki.due_month > sqlc.arg(due_month)
ORDER BY ki.due_month, ki.id;

-- name: SumOutstandingInstallmentsForEmployee :one
-- Everything still owed on the employee's processed kasbons.
SELECT COALESCE(SUM(ki.amount), 0)::bigint
FROM kasbon_installments ki
JOIN kasbons k ON k.id = ki.kasbon_id
WHERE k.employee_id = $1 AND k.status = 'processed' AND ki.status = 'pending';

-- name: AddToKasbonInstallment :exec
-- Adds an amount to a kasbon's installment for a month, creating it if there is
-- none (one installment per kasbon per month).
INSERT INTO kasbon_installments (id, kasbon_id, due_month, amount, payroll_line_id, status)
VALUES (gen_random_uuid(), sqlc.arg(kasbon_id), sqlc.arg(due_month), sqlc.arg(amount), sqlc.narg(payroll_line_id), sqlc.arg(status))
ON CONFLICT (kasbon_id, due_month) DO UPDATE
SET amount = kasbon_installments.amount + EXCLUDED.amount,
    payroll_line_id = EXCLUDED.payroll_line_id,
    status = EXCLUDED.status;

-- name: UpdateKasbonInstallmentAmount :exec
UPDATE kasbon_installments SET amount = sqlc.arg(amount) WHERE id = sqlc.arg(id);

-- name: DeleteKasbonInstallment :exec
DELETE FROM kasbon_installments WHERE id = $1;

-- name: DeletePendingKasbonInstallments :exec
-- Drops a kasbon's unpaid installments; deducted ones are history and stay.
DELETE FROM kasbon_installments WHERE kasbon_id = $1 AND status = 'pending';

-- name: ListDeductedInstallmentMonths :many
SELECT due_month FROM kasbon_installments
WHERE kasbon_id = $1 AND status = 'deducted'
ORDER BY due_month;

-- name: SumKasbonInstallmentsByStatus :one
SELECT COALESCE(SUM(amount) FILTER (WHERE status = 'deducted'), 0)::bigint AS deducted,
       COALESCE(SUM(amount) FILTER (WHERE status = 'pending'), 0)::bigint  AS pending
FROM kasbon_installments
WHERE kasbon_id = $1;
