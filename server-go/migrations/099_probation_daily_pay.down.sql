ALTER TABLE payroll_lines DROP COLUMN IF EXISTS probation_days;
DROP TABLE IF EXISTS probation_daily_payments;
DROP TRIGGER IF EXISTS trg_employees_probation_end ON employees;
DROP FUNCTION IF EXISTS employees_track_probation_end();
ALTER TABLE employees DROP COLUMN IF EXISTS probation_end_date;
