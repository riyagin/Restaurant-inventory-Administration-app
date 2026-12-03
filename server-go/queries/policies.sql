-- Policy registry (migration 097, internal/policy). Definitions live in code;
-- these rows hold each policy's state.

-- name: ListPolicyStates :many
-- Everything policy.Evaluate needs, read once into the cache.
SELECT p.code, p.enabled, p.params, p.version, p.updated_at,
       COALESCE(u.username, '')::text AS updated_by_name
FROM policies p
LEFT JOIN users u ON u.id = p.updated_by;

-- name: ListPolicyRuleModes :many
SELECT policy_code, rule_code, mode FROM policy_rules;

-- name: SyncPolicy :exec
-- Create or refresh a policy's row from its code definition. Never touches
-- the state an admin sets (enabled, params).
INSERT INTO policies (code, category, name, description, version, synced_at)
VALUES (@code, @category, @name, @description, @version, now())
ON CONFLICT (code) DO UPDATE
SET category    = EXCLUDED.category,
    name        = EXCLUDED.name,
    description = EXCLUDED.description,
    version     = EXCLUDED.version,
    synced_at   = now();

-- name: SyncPolicyRule :exec
-- Create a rule at its default mode, or refresh its labels. Never touches mode.
INSERT INTO policy_rules (policy_code, rule_code, name, description, sort_order, mode)
VALUES (@policy_code, @rule_code, @name, @description, @sort_order, @default_mode)
ON CONFLICT (policy_code, rule_code) DO UPDATE
SET name        = EXCLUDED.name,
    description = EXCLUDED.description,
    sort_order  = EXCLUDED.sort_order;

-- name: UpdatePolicyState :exec
UPDATE policies
SET enabled = @enabled, params = @params, updated_by = @updated_by, updated_at = now()
WHERE code = @code;

-- name: UpdatePolicyRuleMode :exec
UPDATE policy_rules
SET mode = @mode, updated_by = @updated_by, updated_at = now()
WHERE policy_code = @policy_code AND rule_code = @rule_code AND mode <> @mode;
