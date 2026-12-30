-- 100: "Tukar Libur" — a leave day that was recorded after the day had passed.
--
-- When field plans change (an employee swaps a day off, or took one that was
-- never keyed in), HR turns an already-past Alpha/working day into leave after
-- the fact. It is still leave for every rule (status = 'leave'); this flag only
-- lets the attendance lists show it as "Tukar Libur" so readers can tell it was
-- entered afterwards. Set by service.ApproveLeave when it writes leave onto a
-- day before the approval date (WIB); cleared when the day is released.
ALTER TABLE attendance_records ADD COLUMN IF NOT EXISTS is_leave_swap BOOLEAN NOT NULL DEFAULT false;

-- Existing data: leave days covered by a backdated, approved request that was
-- decided after the day (historical imports by superuser excluded).
UPDATE attendance_records ar
SET is_leave_swap = true
FROM leave_requests lr
WHERE ar.status = 'leave'
  AND lr.employee_id = ar.employee_id
  AND lr.status = 'approved'
  AND lr.is_backdated
  AND ar.date BETWEEN lr.start_date AND lr.end_date
  AND lr.decided_at IS NOT NULL
  AND (lr.decided_at AT TIME ZONE 'Asia/Jakarta')::date > ar.date
  AND COALESCE(lr.decision_note, '') NOT LIKE 'Data historis%';
