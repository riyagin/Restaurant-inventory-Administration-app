-- POS import audit: what the file said vs what the operator saved.
--
-- On the import screen every amount is an editable field, and the platform
-- commission (GoFood, ShopeeFood, …) is driven by a hand-typed "actually
-- received" figure. Before this migration only the final amounts were kept, so
-- nobody could check afterwards whether an import was keyed in correctly.
--
-- One batch per uploaded file. The Excel file itself is NOT kept — it can be
-- exported from the POS again when needed. What is kept:
--
--   parsed     the parser's aggregates (dates, categories with their payment
--              breakdown, payments, totals) — written by the SERVER at parse
--              time, never taken from the client, so the "original" side of the
--              comparison cannot be edited along with the figures it audits.
--              Transaction rows are left out: they are the bulk of the result and
--              the comparison does not need them.
--   submitted  what was confirmed, summed over the file's dates, plus the
--              commission inputs. Kept here as well as in pos_import_lines so the
--              record survives the import being deleted.
--
-- A batch is confirmed at most once (confirmed_at), so one parse cannot be
-- replayed into a second set of imports. Unconfirmed batches older than a week
-- are swept on the next parse.

CREATE TABLE pos_import_batches (
  id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  filename     TEXT        NOT NULL DEFAULT '',
  parsed       JSONB       NOT NULL CHECK (jsonb_typeof(parsed) = 'object'),
  parsed_by    UUID        REFERENCES users(id) ON DELETE SET NULL,
  parsed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  submitted    JSONB       CHECK (submitted IS NULL OR jsonb_typeof(submitted) = 'object'),
  confirmed_by UUID        REFERENCES users(id) ON DELETE SET NULL,
  confirmed_at TIMESTAMPTZ,
  CHECK ((submitted IS NULL) = (confirmed_at IS NULL))
);

CREATE INDEX pos_import_batches_unconfirmed_idx
  ON pos_import_batches (parsed_at) WHERE confirmed_at IS NULL;

ALTER TABLE pos_imports
  ADD COLUMN batch_id UUID REFERENCES pos_import_batches(id) ON DELETE SET NULL;

CREATE INDEX pos_imports_batch_id_idx ON pos_imports (batch_id);
