-- A day the employee worked a different shift than the one rostered, agreed
-- verbally with the manager / staff in charge and corrected afterwards on
-- Koreksi Kehadiran. The day is judged against this shift instead of the
-- roster (service.ScheduleWithShift), and it is recorded as fine: no late /
-- early / missing-punch flag, so no pay cut and no performance violation.
-- The approved roster (shift_assignments) is left as it was planned.
ALTER TABLE attendance_records
  ADD COLUMN served_shift_id UUID REFERENCES shift_definitions(id) ON DELETE RESTRICT;
