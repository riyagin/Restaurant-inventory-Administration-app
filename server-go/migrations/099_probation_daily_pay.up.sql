-- 099: Probation employees are paid in cash every day, outside payroll.
--
-- (1) employees.probation_end_date remembers the last day of probation after
--     the employee has moved on (tetap / kontrak). contract_end_date is cleared
--     by the transition, but payroll still has to know which days of a period
--     were already paid in cash. A trigger copies contract_end_date into it
--     whenever the row is (or becomes) a probation, so every write path keeps
--     it without having to remember to. A transition to tetap before the
--     scheduled end clamps it to the day before the effective date (handler).
-- (2) probation_daily_payments: one cash payment per employee per day.
--     Posting: Dr Beban Gaji - <cabang> / Cr Kas. Cancelled rows stay (the
--     ledger is unwound by a reversal, never rewritten).
-- (3) payroll_lines.probation_days: how many days of the period fell inside
--     probation and were therefore taken out of the base salary.

ALTER TABLE employees ADD COLUMN IF NOT EXISTS probation_end_date DATE;

UPDATE employees SET probation_end_date = contract_end_date
WHERE employment_type = 'probation';

CREATE OR REPLACE FUNCTION employees_track_probation_end() RETURNS trigger AS $$
BEGIN
  IF NEW.employment_type = 'probation' THEN
    NEW.probation_end_date := NEW.contract_end_date;
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_employees_probation_end ON employees;
CREATE TRIGGER trg_employees_probation_end
  BEFORE INSERT OR UPDATE ON employees
  FOR EACH ROW EXECUTE FUNCTION employees_track_probation_end();

CREATE TABLE IF NOT EXISTS probation_daily_payments (
  id               UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  employee_id      UUID        NOT NULL REFERENCES employees(id),
  -- Frozen at payment time: moving the employee later must not move the cost.
  branch_id        UUID        NOT NULL REFERENCES branches(id),
  pay_date         DATE        NOT NULL,
  amount           BIGINT      NOT NULL CHECK (amount > 0),
  -- The wage structure's daily rate on pay_date, kept for reference only.
  daily_rate       BIGINT      NOT NULL DEFAULT 0,
  note             TEXT        NOT NULL DEFAULT '',
  status           TEXT        NOT NULL DEFAULT 'paid' CHECK (status IN ('paid', 'cancelled')),
  journal_entry_id UUID        REFERENCES journal_entries(id),
  paid_by          UUID        REFERENCES users(id) ON DELETE SET NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  cancelled_by     UUID        REFERENCES users(id) ON DELETE SET NULL,
  cancelled_at     TIMESTAMPTZ,
  cancel_reason    TEXT        NOT NULL DEFAULT ''
);

-- A day is paid at most once; a cancelled payment frees the day again.
CREATE UNIQUE INDEX IF NOT EXISTS uq_probation_payment_day
  ON probation_daily_payments (employee_id, pay_date) WHERE status = 'paid';
CREATE INDEX IF NOT EXISTS idx_probation_payments_date ON probation_daily_payments (pay_date);

ALTER TABLE payroll_lines ADD COLUMN IF NOT EXISTS probation_days INTEGER NOT NULL DEFAULT 0;
