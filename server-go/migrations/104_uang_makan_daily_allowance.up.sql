-- Uang makan is paid in cash day by day and must never enter gross / net pay
-- (nor the bank export, which pays net). A component named "Uang Makan" had
-- been created with type 'allowance', so payroll added it to salary. Make every
-- such component a daily_allowance, and take it back out of the lines of
-- payroll periods still open. Closed / paid periods are history and stay.

WITH fixed AS (
  UPDATE payroll_line_components plc
  SET type = 'daily_allowance'
  FROM payroll_lines l
  JOIN payroll_periods p ON p.id = l.payroll_period_id
  WHERE plc.payroll_line_id = l.id
    AND p.status = 'open'
    AND plc.type = 'allowance'
    AND plc.name ~* 'uang\s*makan'
  RETURNING plc.payroll_line_id, plc.amount
), per_line AS (
  SELECT payroll_line_id, SUM(amount) AS amount FROM fixed GROUP BY payroll_line_id
)
UPDATE payroll_lines l
SET allowance_total = l.allowance_total - pl.amount,
    gross_pay       = l.gross_pay - pl.amount,
    net_pay         = l.net_pay - pl.amount,
    reviewed        = false,
    reviewed_by     = NULL,
    reviewed_at     = NULL
FROM per_line pl
WHERE l.id = pl.payroll_line_id;

UPDATE wage_components
SET type = 'daily_allowance'
WHERE type = 'allowance' AND name ~* 'uang\s*makan';
