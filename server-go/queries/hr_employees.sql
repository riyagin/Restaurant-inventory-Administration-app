-- name: ListPositions :many
SELECT id, name, is_active, created_at
FROM positions
ORDER BY name;

-- name: GetPositionByID :one
SELECT id, name, is_active, created_at
FROM positions
WHERE id = $1;

-- name: CreatePosition :one
INSERT INTO positions (id, name, is_active)
VALUES (gen_random_uuid(), $1, $2)
RETURNING id, name, is_active, created_at;

-- name: UpdatePosition :one
UPDATE positions
SET name = $1, is_active = $2
WHERE id = $3
RETURNING id, name, is_active, created_at;

-- name: DeletePosition :exec
DELETE FROM positions WHERE id = $1;

-- name: CountEmployeesByPosition :one
SELECT COUNT(*) FROM employees WHERE position_id = $1;

-- name: GetMaxEmployeeCodeSeq :one
-- Returns the highest numeric suffix among auto-generated EMP-#### codes.
SELECT COALESCE(MAX(CAST(SUBSTRING(employee_code FROM 5) AS INTEGER)), 0)::int AS max_seq
FROM employees
WHERE employee_code ~ '^EMP-[0-9]+$';

-- name: GetEmployeeByID :one
SELECT
    e.id, e.employee_code, e.full_name, e.dob, e.join_date,
    e.position_id, p.name AS position_name,
    e.branch_id, b.name AS branch_name,
    e.division_id, d.name AS division_name, e.is_delivery_staff,
    e.phone, e.email, e.address, e.national_id,
    e.bank_name, e.bank_account_number, e.bank_account_holder,
    e.photo_path, e.user_id, e.status,
    e.employment_type, e.contract_end_date, e.permanent_since, e.resign_date, e.probation_end_date,
    e.overtime_multiplier,
    e.created_at, e.updated_at,
    (e.face_embedding IS NOT NULL)::bool AS has_face, e.face_enrolled_at
FROM employees e
JOIN positions p ON p.id = e.position_id
JOIN branches  b ON b.id = e.branch_id
LEFT JOIN divisions d ON d.id = e.division_id
WHERE e.id = $1;

-- name: ResignEmployee :exec
-- Marks an employee as resigned (mengundurkan diri), stamping the effective date.
UPDATE employees
SET status = 'resigned',
    resign_date = $2,
    updated_at = now()
WHERE id = $1;

-- name: TransitionEmployeeToPermanent :exec
UPDATE employees
SET employment_type = 'permanent',
    permanent_since = $2,
    contract_end_date = NULL,
    updated_at = now()
WHERE id = $1;

-- name: ListExpiringContracts :many
-- Active contract employees whose contract ends within the given window
-- (in days from today) — including any already past due. Ordered soonest first.
SELECT
    e.id, e.employee_code, e.full_name,
    e.position_id, p.name AS position_name,
    e.branch_id, b.name AS branch_name,
    e.contract_end_date,
    (e.contract_end_date - CURRENT_DATE)::int AS days_remaining
FROM employees e
JOIN positions p ON p.id = e.position_id
JOIN branches  b ON b.id = e.branch_id
WHERE e.status = 'active'
  AND e.employment_type = 'contract'
  AND e.contract_end_date IS NOT NULL
  AND e.contract_end_date <= (CURRENT_DATE + sqlc.arg(within_days)::int)
ORDER BY e.contract_end_date;

-- name: GetEmployeePhotoPath :one
SELECT photo_path FROM employees WHERE id = $1;

-- name: CreateEmployee :one
INSERT INTO employees (
    id, employee_code, full_name, dob, join_date,
    position_id, branch_id, phone, email, address, national_id,
    bank_name, bank_account_number, bank_account_holder,
    user_id, status, employment_type, contract_end_date
)
VALUES (
    gen_random_uuid(), $1, $2, $3, $4,
    $5, $6, $7, $8, $9, $10,
    $11, $12, $13,
    $14, $15, $16, $17
)
RETURNING id;

-- name: UpdateEmployee :one
UPDATE employees e SET
    employee_code = $1,
    full_name = $2,
    dob = $3,
    join_date = $4,
    position_id = $5,
    branch_id = $6,
    phone = $7,
    email = $8,
    address = $9,
    national_id = $10,
    bank_name = $11,
    bank_account_number = $12,
    bank_account_holder = $13,
    user_id = $14,
    status = $15,
    employment_type = $16,
    contract_end_date = $17,
    -- The home division belongs to a branch; moving branches drops it rather
    -- than leave the employee counted in another branch's coverage. Set it
    -- explicitly with SetEmployeeDivision.
    division_id = CASE WHEN branch_id = $6 THEN division_id ELSE NULL END,
    updated_at = now()
WHERE id = $18
RETURNING id;

-- name: SetEmployeeDivision :exec
-- Home division: which division the employee is counted in for manpower
-- planning (a day's shift assignment may override it). Unrelated to the job
-- position, which drives the wage structure.
UPDATE employees SET division_id = $2, updated_at = now() WHERE id = $1;

-- name: SetEmployeeOvertimeMultiplier :exec
-- The employee's overtime multiplier (hourly rate × this). NULL takes the
-- default for new employees (payroll_settings.overtime_multiplier).
UPDATE employees e SET
    overtime_multiplier = COALESCE(
        sqlc.narg(multiplier)::numeric,
        (SELECT ps.overtime_multiplier FROM payroll_settings ps WHERE ps.id = 1),
        2.5),
    updated_at = now()
WHERE e.id = sqlc.arg(id);

-- name: GetEmployeeOvertimeMultiplier :one
SELECT overtime_multiplier FROM employees WHERE id = $1;

-- name: UpdateEmployeePhotoPath :exec
UPDATE employees SET photo_path = $1, updated_at = now() WHERE id = $2;

-- name: DeleteEmployee :exec
DELETE FROM employees WHERE id = $1;
