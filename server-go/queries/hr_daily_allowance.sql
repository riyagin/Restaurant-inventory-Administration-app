-- name: ListDailyAllowanceByBranchForPeriod :many
-- The uang makan handed out in cash during a payroll period, summed per
-- branch: the daily_allowance components snapshotted on its lines plus the
-- extra uang makan for holidays worked (payroll_lines.public_holiday_amount).
-- The month's expense for that cash.
SELECT e.branch_id, b.name AS branch_name,
       (COALESCE(SUM(pl.public_holiday_amount), 0)
        + COALESCE(SUM((SELECT SUM(plc.amount) FROM payroll_line_components plc
                        WHERE plc.payroll_line_id = pl.id AND plc.type = 'daily_allowance')), 0))::bigint AS total
FROM payroll_lines pl
JOIN employees e ON e.id = pl.employee_id
LEFT JOIN branches b ON b.id = e.branch_id
WHERE pl.payroll_period_id = $1
GROUP BY e.branch_id, b.name
ORDER BY b.name;
