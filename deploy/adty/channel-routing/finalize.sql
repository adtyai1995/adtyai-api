\set ON_ERROR_STOP on
-- Irreversible. Run separately after the rollback window closes.
BEGIN;
\ir lib/pg18.sql
LOCK TABLE channels, abilities IN SHARE ROW EXCLUSIVE MODE;
\ir lib/readiness.sql
ALTER TABLE abilities DROP COLUMN IF EXISTS priority, DROP COLUMN IF EXISTS weight;
ALTER TABLE channels DROP COLUMN IF EXISTS priority, DROP COLUMN IF EXISTS weight;
COMMIT;
