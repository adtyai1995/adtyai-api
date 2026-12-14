\set ON_ERROR_STOP on
BEGIN;
\ir lib/pg18.sql

-- Old binaries ignore the new column. Never infer either value from legacy routing.
ALTER TABLE channels
    ADD COLUMN IF NOT EXISTS channel_source varchar(32),
    ADD COLUMN IF NOT EXISTS supply_cost_multiplier numeric;
COMMIT;
