-- The approved overtime-request hours a payroll line was last synced to.
-- overtime_hours is what the line pays; overtime_hours − overtime_request_hours
-- is the reviewer's own correction. Approving, cancelling or deleting a request
-- (and "Perbarui Potongan") moves overtime_hours by the change in approved
-- hours only, so the correction survives; regenerating a line keeps it too.
ALTER TABLE payroll_lines
  ADD COLUMN overtime_request_hours NUMERIC(6,2) NOT NULL DEFAULT 0;

-- Backfill. Unreviewed lines: treat what they carry as coming from requests,
-- so the next sync catches them up to the approved total. Reviewed lines in an
-- open period: anchor on today's approved total, so the figure the reviewer
-- signed off on stays and only later changes move it. Closed lines are never
-- synced; give them their own hours.
UPDATE payroll_lines SET overtime_request_hours = overtime_hours;

UPDATE payroll_lines l
SET overtime_request_hours = COALESCE((
      SELECT SUM(o.hours) FROM overtime_requests o
      WHERE o.employee_id = l.employee_id
        AND o.date BETWEEN p.start_date AND p.end_date
        AND o.status = 'approved'), 0)
FROM payroll_periods p
WHERE p.id = l.payroll_period_id AND p.status = 'open' AND l.reviewed;
