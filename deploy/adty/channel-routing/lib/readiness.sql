\ir config.sql
\ir targets.sql

CREATE TEMP TABLE routing_review ON COMMIT DROP AS
SELECT c.id, c.status,
       pg_temp.valid_channel_source(c.channel_source) AS source_ok,
       pg_temp.valid_channel_cost(c.supply_cost_multiplier) AS cost_ok,
       EXISTS (SELECT FROM routing_targets t WHERE t.channel_id = c.id) AS has_targets
FROM channels c;

SELECT id, status, source_ok, cost_ok, has_targets
FROM routing_review
WHERE NOT (source_ok AND cost_ok AND has_targets)
ORDER BY status, id;

-- Include both sides. An absent ability, an extra enabled ability or a different
-- channel serving the same pair would make the cache and DB disagree.
CREATE TEMP TABLE routing_coverage ON COMMIT DROP AS
SELECT "group", model,
       count(t.channel_id) AS declared, count(a.channel_id) AS db_enabled,
       count(*) FILTER (WHERE t.channel_id IS NOT NULL AND a.channel_id IS NOT NULL
                        AND r.source_ok AND r.cost_ok) AS ready,
       array_agg(t.channel_id ORDER BY t.channel_id) FILTER (WHERE a.channel_id IS NULL) AS missing_ids,
       array_agg(a.channel_id ORDER BY a.channel_id) FILTER (WHERE t.channel_id IS NULL) AS extra_ids
FROM (SELECT * FROM routing_targets WHERE enabled) t
FULL JOIN (SELECT "group", model, channel_id FROM abilities WHERE enabled) a
    USING ("group", model, channel_id)
LEFT JOIN routing_review r ON r.id = t.channel_id
GROUP BY "group", model;

SELECT * FROM routing_coverage ORDER BY "group", model;
DO $$
BEGIN
    IF EXISTS (SELECT FROM routing_review WHERE status = 1 AND NOT (source_ok AND cost_ok AND has_targets))
       OR EXISTS (SELECT FROM routing_coverage WHERE ready = 0 OR ready <> declared OR ready <> db_enabled) THEN
        RAISE EXCEPTION 'Channel cutover blocked: check enabled channels and group/model coverage';
    END IF;
END $$;
