-- Overtime is priced per employee: hourly rate (base ÷ 26 ÷ branch work hours)
-- × the employee's own multiplier. payroll_settings.overtime_multiplier stays
-- as the default a new employee starts with (onboarding prefill, HR import).
--
-- Existing employees keep the multiplier payroll was using for them, so no
-- one's pay moves with this migration; the default for new hires becomes 2.5.
ALTER TABLE employees
  ADD COLUMN overtime_multiplier NUMERIC(4,2) NOT NULL DEFAULT 2.5
  CONSTRAINT employees_overtime_multiplier_range CHECK (overtime_multiplier BETWEEN 1 AND 5);

UPDATE employees
SET overtime_multiplier = LEAST(5, GREATEST(1,
  COALESCE((SELECT overtime_multiplier FROM payroll_settings WHERE id = 1), 2.5)));

UPDATE payroll_settings SET overtime_multiplier = 2.5 WHERE id = 1;
