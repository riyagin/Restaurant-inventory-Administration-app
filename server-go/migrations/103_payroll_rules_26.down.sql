-- The previous working_days_per_month / daily_rate values are not restored.
DROP TABLE IF EXISTS payroll_line_adjustments;
ALTER TABLE payroll_lines
  DROP COLUMN IF EXISTS unused_leave_amount,
  DROP COLUMN IF EXISTS unused_leave_days;
