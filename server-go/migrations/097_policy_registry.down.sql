-- Restore the kasbon columns on hr_policy_settings from the registry state.
ALTER TABLE hr_policy_settings
  ADD COLUMN kasbon_window_start_day INT     NOT NULL DEFAULT 10 CHECK (kasbon_window_start_day BETWEEN 1 AND 31),
  ADD COLUMN kasbon_window_end_day   INT     NOT NULL DEFAULT 20 CHECK (kasbon_window_end_day BETWEEN 1 AND 31),
  ADD COLUMN kasbon_max_amount       BIGINT  NOT NULL DEFAULT 500000 CHECK (kasbon_max_amount >= 0),
  ADD COLUMN kasbon_max_installments INT     NOT NULL DEFAULT 2 CHECK (kasbon_max_installments BETWEEN 1 AND 12),
  ADD COLUMN kasbon_permanent_only   BOOLEAN NOT NULL DEFAULT true,
  ADD COLUMN kasbon_min_score        INT     NOT NULL DEFAULT 70 CHECK (kasbon_min_score BETWEEN 0 AND 100),
  ADD COLUMN kasbon_priority_score   INT     NOT NULL DEFAULT 90 CHECK (kasbon_priority_score BETWEEN 0 AND 100),
  ADD CHECK (kasbon_window_start_day <= kasbon_window_end_day),
  ADD CHECK (kasbon_min_score <= kasbon_priority_score);

UPDATE hr_policy_settings s SET
  kasbon_window_start_day = COALESCE((p.params->>'window_start_day')::int, 10),
  kasbon_window_end_day   = COALESCE((p.params->>'window_end_day')::int, 20),
  kasbon_max_amount       = COALESCE((p.params->>'max_amount')::bigint, 500000),
  kasbon_max_installments = COALESCE((p.params->>'max_installments')::int, 2),
  kasbon_min_score        = COALESCE((p.params->>'min_score')::int, 70),
  kasbon_priority_score   = COALESCE((p.params->>'priority_score')::int, 90),
  kasbon_permanent_only   = COALESCE((SELECT r.mode <> 'off' FROM policy_rules r
                                      WHERE r.policy_code = p.code AND r.rule_code = 'permanent_only'), true)
FROM policies p
WHERE s.id = 1 AND p.code = 'kasbon.request';

DROP TABLE policy_rules;
DROP TABLE policies;
