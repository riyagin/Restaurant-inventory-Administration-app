-- Payroll rules (Dec 2026):
--   * The daily wage is always base salary / 26. A full month pays the base
--     salary whatever the period length; every day added or cut is base / 26.
--     working_days_per_month stays as a column but is always 26.
--   * Leave allowance days not taken (of the 4 per period) are paid out at the
--     daily wage: payroll_lines.unused_leave_days / unused_leave_amount, part of
--     gross pay.
--   * Every cut on a payroll line can be overridden by hand during review, with
--     a note: payroll_line_adjustments. The line's own column holds the amount
--     in force; calculated_amount keeps what the system derived.

UPDATE wage_structures
SET working_days_per_month = 26,
    daily_rate = (base_salary + 13) / 26
WHERE working_days_per_month <> 26 OR daily_rate <> (base_salary + 13) / 26;

UPDATE position_wage_templates SET working_days_per_month = 26 WHERE working_days_per_month <> 26;

ALTER TABLE payroll_lines
  ADD COLUMN unused_leave_days   INT    NOT NULL DEFAULT 0,
  ADD COLUMN unused_leave_amount BIGINT NOT NULL DEFAULT 0;

CREATE TABLE payroll_line_adjustments (
  payroll_line_id   UUID        NOT NULL REFERENCES payroll_lines(id) ON DELETE CASCADE,
  kind              TEXT        NOT NULL CHECK (kind IN ('kasbon', 'unpaid_leave', 'half_day', 'attendance_cut')),
  calculated_amount BIGINT      NOT NULL,
  amount            BIGINT      NOT NULL CHECK (amount >= 0),
  note              TEXT        NOT NULL CHECK (btrim(note) <> ''),
  updated_by        UUID        REFERENCES users(id) ON DELETE SET NULL,
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (payroll_line_id, kind)
);
