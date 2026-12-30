-- 101: Ubah Status Kehadiran — change a day's attendance status after the fact.
--
-- The common field problem is a day with no data at all: the employee worked
-- (on time or late) but nothing was punched, or a day was reconciled Alpa that
-- should not have been. Koreksi Kehadiran works on days that carry data; this
-- is the request behind the "Riwayat Kehadiran" dialog on the attendance
-- dashboard, where a day's status is set directly:
--
--   present   Hadir            — check-in (and optionally check-out) typed in
--   late      Terlambat        — the same, with the actual (late) arrival time;
--                                lateness is still derived from the shift
--   no_punch  Hadir Tanpa Absen — present, no times (forgot both scans)
--   absent    Alpa             — absent, times cleared
--   shift     Atur Shift       — set the day's rostered shift only; status and
--                                times stay, the day is re-judged against it
--
-- Any kind may also carry shift_id: the shift the day should have been
-- rostered on. A past day's roster is otherwise read-only, and a day with no
-- shift is never judged late ("Tanpa Shift"), so a late arrival keyed in after
-- the fact usually needs its shift set too. Applying writes shift_assignments
-- (division kept) and retires any open shift_change_requests for that cell.
--
-- A superuser's change is applied at once (the row is stored already approved,
-- for the audit trail); anyone else's waits in Persetujuan for a manager.
-- Times are stored as the instants they will be written (manual source), so
-- the approver sees exactly what will be applied.
CREATE TABLE attendance_status_requests (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  employee_id   UUID        NOT NULL REFERENCES employees(id) ON DELETE CASCADE,
  date          DATE        NOT NULL,
  kind          TEXT        NOT NULL CHECK (kind IN ('present', 'late', 'no_punch', 'absent', 'shift')),
  shift_id      UUID        REFERENCES shift_definitions(id) ON DELETE RESTRICT,
  -- The day's shift when the request was filed (display only).
  prev_shift_id UUID        REFERENCES shift_definitions(id) ON DELETE SET NULL,
  check_in      TIMESTAMPTZ,
  check_out     TIMESTAMPTZ,
  -- The day's status when the request was filed ('' = no record), for display.
  prev_status   TEXT        NOT NULL DEFAULT '',
  reason        TEXT        NOT NULL,
  status        TEXT        NOT NULL DEFAULT 'pending'
                            CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
  is_backdated  BOOLEAN     NOT NULL DEFAULT false,
  created_by    UUID        REFERENCES users(id) ON DELETE SET NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  decided_by    UUID        REFERENCES users(id) ON DELETE SET NULL,
  decided_at    TIMESTAMPTZ,
  decision_note TEXT,
  -- A present / late change names its arrival; no_punch / absent carry no
  -- times; a shift-only change carries a shift and no times.
  CONSTRAINT attendance_status_requests_times CHECK (
    (kind IN ('present', 'late') AND check_in IS NOT NULL)
    OR (kind IN ('no_punch', 'absent') AND check_in IS NULL AND check_out IS NULL)
    OR (kind = 'shift' AND check_in IS NULL AND check_out IS NULL AND shift_id IS NOT NULL)
  )
);
CREATE INDEX idx_attendance_status_requests_emp_date ON attendance_status_requests (employee_id, date);
CREATE INDEX idx_attendance_status_requests_status ON attendance_status_requests (status);
-- At most one change waiting per employee and day.
CREATE UNIQUE INDEX uq_attendance_status_requests_pending
  ON attendance_status_requests (employee_id, date)
  WHERE status = 'pending';
