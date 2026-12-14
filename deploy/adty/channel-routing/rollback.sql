\set ON_ERROR_STOP on
-- Drain all writers before running this, then cold-start the old nodes.
BEGIN;
\ir lib/pg18.sql
LOCK TABLE channels, abilities IN SHARE ROW EXCLUSIVE MODE;
\ir lib/targets.sql

-- The legacy cache reads channels. Its getters treat absent values as zero.
-- New binaries may have deleted and reinserted abilities without these values.
CREATE TEMP TABLE legacy_routes ON COMMIT DROP AS
SELECT t.*, c.tag, coalesce(c.priority, 0) AS priority, coalesce(c.weight, 0) AS weight
FROM routing_targets t JOIN channels c ON c.id = t.channel_id;

MERGE INTO abilities a USING legacy_routes s
ON a.channel_id = s.channel_id AND a."group" = s."group" AND a.model = s.model
WHEN MATCHED AND (a.enabled, a.tag, a.priority, a.weight)
    IS DISTINCT FROM (s.enabled, s.tag, s.priority, s.weight) THEN
    UPDATE SET enabled = s.enabled, tag = s.tag, priority = s.priority, weight = s.weight
WHEN NOT MATCHED BY TARGET THEN
    INSERT ("group", model, channel_id, enabled, tag, priority, weight)
    VALUES (s."group", s.model, s.channel_id, s.enabled, s.tag, s.priority, s.weight)
WHEN NOT MATCHED BY SOURCE THEN DELETE;

DO $$
BEGIN
    IF EXISTS (
        SELECT FROM legacy_routes s FULL JOIN abilities a USING (channel_id, "group", model)
        WHERE a.channel_id IS NULL OR s.channel_id IS NULL
           OR (a.enabled, a.tag, a.priority, a.weight) IS DISTINCT FROM (s.enabled, s.tag, s.priority, s.weight)
    ) THEN
        RAISE EXCEPTION 'Legacy abilities still differ from channels';
    END IF;
END $$;
COMMIT;
