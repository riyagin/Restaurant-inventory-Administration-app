DELETE FROM attendance_records WHERE status = 'closed';
ALTER TABLE attendance_records DROP CONSTRAINT IF EXISTS attendance_records_status_check;
ALTER TABLE attendance_records ADD CONSTRAINT attendance_records_status_check
  CHECK (status IN ('present', 'absent', 'leave', 'holiday'));

DROP TABLE IF EXISTS branch_closures;
