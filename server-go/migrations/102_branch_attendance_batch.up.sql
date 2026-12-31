-- Branches whose attendance arrives as a periodic fingerprint file instead of
-- live kiosk punches. For them, a day after attendance_data_through has no data
-- yet: the nightly job must not mark it Alpa and evaluation must not judge it,
-- or every employee's score collapses until the monthly import lands.
ALTER TABLE branches
  ADD COLUMN attendance_mode TEXT NOT NULL DEFAULT 'live'
    CHECK (attendance_mode IN ('live', 'batch')),
  ADD COLUMN attendance_data_through DATE;

COMMENT ON COLUMN branches.attendance_mode IS
  'live = kiosk/face punches judged nightly; batch = periodic fingerprint import';
COMMENT ON COLUMN branches.attendance_data_through IS
  'batch mode: punches are complete through this date (advanced by each import)';
