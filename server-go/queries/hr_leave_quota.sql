-- Monthly paid-leave allowance (migration 077). The Go in
-- internal/db/hr_leave_quota.sql.go is hand-written to match this file.

-- name: InsertLeaveQuotaUsage :exec
INSERT INTO leave_quota_usage (leave_request_id, employee_id, date, cost)
VALUES ($1, $2, $3, $4)
ON CONFLICT (employee_id, date) DO NOTHING;

-- name: DeleteLeaveQuotaUsageFrom :exec
-- Refunds a cancelled leave's allowance for every day on or after from_date.
DELETE FROM leave_quota_usage
WHERE leave_request_id = sqlc.arg(leave_request_id) AND date >= sqlc.arg(from_date);

-- name: DeleteLeaveQuotaUsageOnDate :exec
-- Refunds the allowance of one released day of a leave (the employee came in).
DELETE FROM leave_quota_usage
WHERE leave_request_id = sqlc.arg(leave_request_id) AND date = sqlc.arg(day);

-- name: MoveLeaveQuotaUsageAfter :exec
-- When a leave is split around a released day, the days after it move to the
-- new request with the allowance they already drew — nothing is re-charged.
UPDATE leave_quota_usage
SET leave_request_id = sqlc.arg(to_request_id)
WHERE leave_request_id = sqlc.arg(from_request_id) AND date > sqlc.arg(after_date);

-- name: SumLeaveQuotaUsage :one
SELECT COALESCE(SUM(cost), 0)::int
FROM leave_quota_usage
WHERE employee_id = sqlc.arg(employee_id) AND date >= sqlc.arg(from_date) AND date < sqlc.arg(to_date);

-- name: GetLeaveMonthlyQuota :one
SELECT quota_days FROM leave_monthly_quotas
WHERE employee_id = $1 AND month = $2;

-- name: UpsertLeaveMonthlyQuota :exec
INSERT INTO leave_monthly_quotas (employee_id, month, quota_days)
VALUES ($1, $2, $3)
ON CONFLICT (employee_id, month) DO UPDATE SET quota_days = EXCLUDED.quota_days;

-- name: ListLeaveQuotaMonths :many
-- Usage and override per month in [$2, $3) for one employee. Months with
-- neither are absent; the caller fills them with the default.
SELECT m.month::date AS month,
       COALESCE(u.used, 0)::int AS used_days,
       q.quota_days
FROM (
  SELECT date_trunc('month', lu.date)::date AS month FROM leave_quota_usage lu
  WHERE lu.employee_id = sqlc.arg(employee_id) AND lu.date >= sqlc.arg(from_date) AND lu.date < sqlc.arg(to_date)
  UNION
  SELECT lq.month FROM leave_monthly_quotas lq
  WHERE lq.employee_id = sqlc.arg(employee_id) AND lq.month >= sqlc.arg(from_date) AND lq.month < sqlc.arg(to_date)
) m
LEFT JOIN (
  SELECT date_trunc('month', lu2.date)::date AS month, SUM(lu2.cost) AS used
  FROM leave_quota_usage lu2
  WHERE lu2.employee_id = sqlc.arg(employee_id) AND lu2.date >= sqlc.arg(from_date) AND lu2.date < sqlc.arg(to_date)
  GROUP BY 1
) u ON u.month = m.month
LEFT JOIN leave_monthly_quotas q ON q.employee_id = sqlc.arg(employee_id) AND q.month = m.month
ORDER BY m.month;

-- name: ListMonthlyLeaveBalances :many
-- Every active employee's allowance for the period labelled month, and their
-- usage over that period's dates [from_date, to_date) — see LeavePeriodRange.
-- default_quota is the allowance for employees without an override.
SELECT e.id AS employee_id, e.full_name AS employee_name, e.employee_code, COALESCE(b.name, 'Tanpa Cabang')::text AS branch_name,
       COALESCE(q.quota_days, sqlc.arg(default_quota)::int)::int AS quota_days,
       (q.quota_days IS NOT NULL)::bool AS overridden,
       COALESCE((SELECT SUM(u.cost) FROM leave_quota_usage u
                 WHERE u.employee_id = e.id AND u.date >= sqlc.arg(from_date)
                   AND u.date < sqlc.arg(to_date)), 0)::int AS used_days
FROM employees e
LEFT JOIN branches b ON b.id = e.branch_id
LEFT JOIN leave_monthly_quotas q ON q.employee_id = e.id AND q.month = sqlc.arg(month)
WHERE e.status = 'active'
ORDER BY COALESCE(b.name, 'Tanpa Cabang'), e.full_name;

-- name: ListLeaveQuotaUsage :many
-- One employee's charged leave days in [from_date, to_date); the caller groups
-- them into allowance periods (LeavePeriodOf).
SELECT date, cost
FROM leave_quota_usage
WHERE employee_id = sqlc.arg(employee_id) AND date >= sqlc.arg(from_date) AND date < sqlc.arg(to_date)
ORDER BY date;
