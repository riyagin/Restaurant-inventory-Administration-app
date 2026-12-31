-- Hari tutup cabang (Dec 2026). The outlets open almost every day of the year,
-- so a public holiday is a normal work day: everyone attends unless on leave,
-- and the nightly reconciliation marks a punch-less holiday Alpa like any other
-- day. What excuses a day is the branch being closed, set by HR on the calendar
-- (Pengaturan Absensi → Kalender Operasional). public_holidays stays for pay
-- only: a weekday holiday worked doubles that day's uang makan.
--
-- branch_id NULL = every branch closed that day.
CREATE TABLE branch_closures (
  id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  branch_id  UUID        REFERENCES branches(id) ON DELETE CASCADE,
  date       DATE        NOT NULL,
  reason     TEXT        NOT NULL,
  created_by UUID        REFERENCES users(id) ON DELETE SET NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One closure per branch per day, and one company-wide closure per day.
CREATE UNIQUE INDEX uq_branch_closures_branch_date ON branch_closures (branch_id, date) WHERE branch_id IS NOT NULL;
CREATE UNIQUE INDEX uq_branch_closures_all_date ON branch_closures (date) WHERE branch_id IS NULL;
CREATE INDEX idx_branch_closures_date ON branch_closures (date);

-- An employee's day while their branch is closed. Written by ReconcileAbsent
-- (never by hand); a punch on the day turns it present.
ALTER TABLE attendance_records DROP CONSTRAINT IF EXISTS attendance_records_status_check;
ALTER TABLE attendance_records ADD CONSTRAINT attendance_records_status_check
  CHECK (status IN ('present', 'absent', 'leave', 'holiday', 'closed'));
