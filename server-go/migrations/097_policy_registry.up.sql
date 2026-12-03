-- Policy registry.
--
-- Business policies (who may file a kasbon, how much, when, …) are defined in
-- code, one file per policy under internal/policy/catalog: the conditions
-- (rules) and the parameters they read. These tables track the state of each
-- registered policy so it can change without a code change:
--
--   policies      one row per policy: on/off, parameter overrides (JSONB,
--                 merged over the defaults in code), definition version.
--   policy_rules  one row per condition of a policy: how it is enforced —
--                 'enforce' (a failure refuses the action), 'warn' (reported,
--                 the action proceeds) or 'off' (not evaluated).
--
-- Rows are created/refreshed from the code on server start (policy.Sync), so a
-- new policy file needs no migration of its own. Sync never overwrites the
-- state (enabled, params, mode) an admin has set.
CREATE TABLE policies (
  code        TEXT        PRIMARY KEY CHECK (code ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
  category    TEXT        NOT NULL,
  name        TEXT        NOT NULL,
  description TEXT        NOT NULL DEFAULT '',
  version     INT         NOT NULL DEFAULT 1 CHECK (version >= 1),
  enabled     BOOLEAN     NOT NULL DEFAULT true,
  params      JSONB       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(params) = 'object'),
  updated_by  UUID        REFERENCES users(id) ON DELETE SET NULL,
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  synced_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE policy_rules (
  policy_code TEXT        NOT NULL REFERENCES policies(code) ON DELETE CASCADE,
  rule_code   TEXT        NOT NULL CHECK (rule_code ~ '^[a-z][a-z0-9_]*$'),
  name        TEXT        NOT NULL,
  description TEXT        NOT NULL DEFAULT '',
  sort_order  INT         NOT NULL DEFAULT 0,
  mode        TEXT        NOT NULL DEFAULT 'enforce' CHECK (mode IN ('enforce', 'warn', 'off')),
  updated_by  UUID        REFERENCES users(id) ON DELETE SET NULL,
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (policy_code, rule_code)
);

-- Kebijakan Kasbon moves out of hr_policy_settings and into the registry,
-- carrying over what HR had configured. The request window has been guidance
-- only (displayed, not enforced), so its rule starts in 'warn'.
INSERT INTO policies (code, category, name, params, updated_by, updated_at)
SELECT 'kasbon.request', 'hr', 'Kebijakan Kasbon',
       jsonb_build_object(
         'window_start_day', kasbon_window_start_day,
         'window_end_day',   kasbon_window_end_day,
         'max_amount',       kasbon_max_amount,
         'max_installments', kasbon_max_installments,
         'min_score',        kasbon_min_score,
         'priority_score',   kasbon_priority_score),
       updated_by, updated_at
FROM hr_policy_settings WHERE id = 1;

INSERT INTO policy_rules (policy_code, rule_code, name, sort_order, mode)
SELECT 'kasbon.request', r.rule_code, r.rule_code, r.sort_order, r.mode
FROM (VALUES
  ('request_window', 1, 'warn'),
  ('permanent_only', 2, (SELECT CASE WHEN kasbon_permanent_only THEN 'enforce' ELSE 'off' END
                         FROM hr_policy_settings WHERE id = 1)),
  ('no_open_kasbon', 3, 'enforce'),
  ('max_amount',     4, 'enforce'),
  ('installments',   5, 'enforce'),
  ('min_score',      6, 'enforce')
) AS r(rule_code, sort_order, mode)
WHERE EXISTS (SELECT 1 FROM policies WHERE code = 'kasbon.request');

-- hr_policy_settings keeps only the payroll cut-off (a setting, not a policy).
-- The multi-column CHECKs on these columns are dropped with them.
ALTER TABLE hr_policy_settings
  DROP COLUMN kasbon_window_start_day,
  DROP COLUMN kasbon_window_end_day,
  DROP COLUMN kasbon_max_amount,
  DROP COLUMN kasbon_max_installments,
  DROP COLUMN kasbon_permanent_only,
  DROP COLUMN kasbon_min_score,
  DROP COLUMN kasbon_priority_score;
