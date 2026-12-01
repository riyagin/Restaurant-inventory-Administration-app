-- Stored scores keep the override values until the month is re-evaluated.
DROP TABLE IF EXISTS performance_score_overrides;
ALTER TABLE attendance_records DROP COLUMN IF EXISTS is_backfill;
