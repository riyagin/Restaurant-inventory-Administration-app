DELETE FROM performance_violations
WHERE policy_id IN (
  SELECT id FROM performance_policies
  WHERE rule_type = 'early_leave'
    AND name IN ('Pulang awal 1 - 10 menit', 'Pulang awal 11 - 20 menit',
                 'Pulang awal 21 - 30 menit', 'Pulang awal lebih dari 30 menit'));
DELETE FROM performance_policies
WHERE rule_type = 'early_leave'
  AND name IN ('Pulang awal 1 - 10 menit', 'Pulang awal 11 - 20 menit',
               'Pulang awal 21 - 30 menit', 'Pulang awal lebih dari 30 menit');
