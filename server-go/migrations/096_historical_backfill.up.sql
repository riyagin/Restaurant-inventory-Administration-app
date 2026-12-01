-- Historical backfill (superuser only, page /hr/backfill).
--
-- Before the attendance system was in use nobody punched, so every past
-- scheduled day was reconciled as 'absent' (Alpha): it cost performance points
-- (scores at 0, grades at the bottom tier) and pay. A superuser now records
-- what actually happened on those days.
--
-- 1. attendance_records.is_backfill marks a day entered from historical data,
--    not from a punch or a correction. A backfilled 'present' day has no punch
--    times and must not be flagged no_punch (service.ExcuseBackfill), so it
--    costs neither points nor pay. A later real punch still rebuilds the day.
-- 2. performance_score_overrides fixes a month's score when only the final
--    result is known. service.RecomputeScore writes the override instead of
--    100 - points, so every reader of performance_scores (payroll grade,
--    kasbon gate, service charge, Evaluasi) sees it with no change of its own.
ALTER TABLE attendance_records
  ADD COLUMN is_backfill BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE performance_score_overrides (
  employee_id  UUID        NOT NULL REFERENCES employees(id) ON DELETE CASCADE,
  period_month DATE        NOT NULL CHECK (EXTRACT(DAY FROM period_month) = 1),
  score        INT         NOT NULL CHECK (score BETWEEN 0 AND 100),
  note         TEXT        NOT NULL,
  set_by       UUID        REFERENCES users(id) ON DELETE SET NULL,
  set_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (employee_id, period_month)
);
