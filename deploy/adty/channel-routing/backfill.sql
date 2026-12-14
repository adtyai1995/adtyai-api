\set ON_ERROR_STOP on
BEGIN;
\ir lib/pg18.sql
\ir lib/config.sql

CREATE TEMP TABLE routing_batch (
    id bigint PRIMARY KEY,
    old_source text,
    old_cost numeric,
    channel_source text NOT NULL CHECK (pg_temp.valid_channel_source(channel_source)),
    supply_cost_multiplier numeric NOT NULL CHECK (pg_temp.valid_channel_cost(supply_cost_multiplier))
) ON COMMIT DROP;
\copy routing_batch FROM pstdin WITH (FORMAT csv, HEADER MATCH)

-- An exact replay is harmless. A stale export must not overwrite a concurrent edit.
DO $$
DECLARE
    conflict_id bigint;
BEGIN
    PERFORM c.id FROM channels c JOIN routing_batch b USING (id) ORDER BY c.id FOR UPDATE OF c;
    SELECT b.id INTO conflict_id
    FROM routing_batch b LEFT JOIN channels c USING (id)
    WHERE c.id IS NULL OR (
        (c.channel_source, c.supply_cost_multiplier) IS DISTINCT FROM (b.old_source, b.old_cost)
        AND (c.channel_source, c.supply_cost_multiplier) IS DISTINCT FROM (b.channel_source, b.supply_cost_multiplier)
    ) LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'Channel % disappeared or changed; export it again', conflict_id;
    END IF;
END $$;

UPDATE channels c
SET channel_source = b.channel_source, supply_cost_multiplier = b.supply_cost_multiplier
FROM routing_batch b
WHERE c.id = b.id AND (c.channel_source, c.supply_cost_multiplier)
    IS DISTINCT FROM (b.channel_source, b.supply_cost_multiplier)
RETURNING c.id, c.channel_source, c.supply_cost_multiplier;
COMMIT;
