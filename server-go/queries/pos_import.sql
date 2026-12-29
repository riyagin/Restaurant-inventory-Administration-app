-- name: ListPOSImports :many
SELECT
    pi.id, pi.description, pi.date, pi.source_file, pi.total_amount, pi.created_at,
    pi.batch_id,
    u.username AS created_by_name
FROM pos_imports pi
LEFT JOIN users u ON u.id = pi.created_by
WHERE ($1::date IS NULL OR pi.date >= $1)
  AND ($2::date IS NULL OR pi.date <= $2)
ORDER BY pi.date DESC, pi.created_at DESC;

-- name: ListAllPOSImportLines :many
SELECT
    pil.id, pil.import_id, pil.account_id, pil.label, pil.amount, pil.line_type,
    a.name AS account_name
FROM pos_import_lines pil
LEFT JOIN accounts a ON a.id = pil.account_id
ORDER BY pil.import_id, pil.line_type DESC, pil.amount DESC;

-- name: GetPOSImportByID :one
SELECT id, description, date, source_file, total_amount, created_by, created_at
FROM pos_imports WHERE id = $1;

-- name: GetPOSImportLines :many
SELECT
    pil.id, pil.import_id, pil.account_id, pil.label, pil.amount, pil.line_type,
    a.name AS account_name
FROM pos_import_lines pil
LEFT JOIN accounts a ON a.id = pil.account_id
WHERE pil.import_id = $1
ORDER BY pil.line_type, pil.label;

-- name: InsertPOSImport :one
INSERT INTO pos_imports (description, date, source_file, total_amount, created_by, batch_id)
VALUES ($1, $2, $3, $4, $5, sqlc.narg(batch_id))
RETURNING id, created_at;

-- name: InsertPOSImportLine :exec
INSERT INTO pos_import_lines (import_id, account_id, label, amount, line_type)
VALUES ($1, $2, $3, $4, $5);

-- name: DeletePOSImportLines :exec
DELETE FROM pos_import_lines WHERE import_id = $1;

-- name: DeletePOSImport :exec
DELETE FROM pos_imports WHERE id = $1;

-- name: GetPOSImportLinesForReversal :many
SELECT account_id, amount, line_type FROM pos_import_lines WHERE import_id = $1;

-- name: InsertPOSImportBatch :one
INSERT INTO pos_import_batches (filename, parsed, parsed_by)
VALUES (sqlc.arg(filename), sqlc.arg(parsed), sqlc.narg(parsed_by))
RETURNING id;

-- name: DeleteStalePOSImportBatches :exec
-- Parses that were never confirmed: the operator abandoned the screen.
DELETE FROM pos_import_batches
WHERE confirmed_at IS NULL AND parsed_at < NOW() - INTERVAL '7 days';

-- name: ClaimPOSImportBatch :one
-- Confirms a batch exactly once. Run inside the confirm transaction: the row
-- lock serialises a double submit, and the loser gets no row back.
UPDATE pos_import_batches
SET submitted = sqlc.arg(submitted), confirmed_by = sqlc.narg(confirmed_by), confirmed_at = NOW()
WHERE id = sqlc.arg(id) AND confirmed_at IS NULL
RETURNING id;

-- name: GetPOSImportBatch :one
SELECT b.id, b.filename, b.parsed, b.parsed_at, b.submitted, b.confirmed_at,
       COALESCE(pu.username, '')::text AS parsed_by_name,
       COALESCE(cu.username, '')::text AS confirmed_by_name
FROM pos_import_batches b
LEFT JOIN users pu ON pu.id = b.parsed_by
LEFT JOIN users cu ON cu.id = b.confirmed_by
WHERE b.id = sqlc.arg(id);

-- name: ListPOSImportBatchesByIDs :many
SELECT id, parsed, submitted
FROM pos_import_batches
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: ListPOSImportsInBatch :many
SELECT id, date, description, total_amount
FROM pos_imports
WHERE batch_id = sqlc.arg(batch_id)
ORDER BY date;
