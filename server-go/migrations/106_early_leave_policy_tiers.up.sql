-- Pulang awal had no points policy at all, so an early departure was cut from
-- pay (service.ComputeAttendanceCut, from the first minute) but never cost
-- points — the handbook (Aturan-Absen-Potongan-Poin §1.2) says it costs both.
-- The tiers mirror the late tiers (1–10 → 2, 11–20 → 3, 21–30 → 4, >30 → 10).
-- The first tier starts at 1 minute so every early leave that is cut also
-- scores. Only seeded when no early_leave policy exists, so an HR setup made
-- since is left alone. Existing days are scored by the next re-evaluation
-- (payroll generation, "Perbarui Potongan", "Evaluasi Bulan Ini").
INSERT INTO performance_policies (name, rule_type, threshold_minutes, points, is_active)
SELECT v.name, 'early_leave', v.threshold, v.points, true
FROM (VALUES
  ('Pulang awal 1 - 10 menit',        1,  2),
  ('Pulang awal 11 - 20 menit',      11,  3),
  ('Pulang awal 21 - 30 menit',      21,  4),
  ('Pulang awal lebih dari 30 menit', 31, 10)
) AS v(name, threshold, points)
WHERE NOT EXISTS (SELECT 1 FROM performance_policies WHERE rule_type = 'early_leave');
