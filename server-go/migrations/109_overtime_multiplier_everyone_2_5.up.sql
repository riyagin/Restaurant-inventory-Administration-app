-- Overtime is paid at 2.5× for everyone. Migration 105 copied the old global
-- multiplier (1.5) onto every existing employee, so almost the whole roster
-- was being paid overtime at 1.5×. Set every employee and the new-hire
-- default to 2.5×.
UPDATE employees SET overtime_multiplier = 2.5 WHERE overtime_multiplier <> 2.5;
UPDATE payroll_settings SET overtime_multiplier = 2.5 WHERE id = 1;

-- Re-price overtime on lines in open periods at 2.5× (same rounding as
-- service.OvertimeAmounts: half up to the rupiah). Gross and net move by the
-- difference; a reviewed line whose net moves is opened for review again.
-- Closed periods keep what they paid.
WITH repriced AS (
  SELECT l.id,
         FLOOR(l.overtime_days  * l.daily_rate           * 2.5 + 0.5)::bigint AS day_amt,
         FLOOR(l.overtime_hours * l.overtime_hourly_rate * 2.5 + 0.5)::bigint AS hour_amt,
         l.overtime_amount + l.overtime_hourly_amount AS old_total
  FROM payroll_lines l
  JOIN payroll_periods p ON p.id = l.payroll_period_id
  WHERE p.status = 'open'
)
UPDATE payroll_lines l
SET overtime_amount        = r.day_amt,
    overtime_hourly_amount = r.hour_amt,
    gross_pay              = l.gross_pay + (r.day_amt + r.hour_amt - r.old_total),
    net_pay                = l.net_pay   + (r.day_amt + r.hour_amt - r.old_total),
    reviewed               = l.reviewed AND (r.day_amt + r.hour_amt = r.old_total),
    reviewed_by            = CASE WHEN r.day_amt + r.hour_amt = r.old_total THEN l.reviewed_by END,
    reviewed_at            = CASE WHEN r.day_amt + r.hour_amt = r.old_total THEN l.reviewed_at END
FROM repriced r
WHERE r.id = l.id AND r.day_amt + r.hour_amt <> r.old_total;
