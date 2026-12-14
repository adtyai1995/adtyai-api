-- GetGroups trims whitespace. GetModels keeps model names verbatim.
-- AddAbilities ignores empty tokens and emits one row per distinct triple.
CREATE TEMP TABLE routing_targets ON COMMIT DROP AS
SELECT DISTINCT c.id AS channel_id, g.name AS "group", m.model,
       c.status IS NOT DISTINCT FROM 1 AS enabled
FROM channels c
CROSS JOIN LATERAL (
    -- Use Go's Unicode White_Space set, independent of the database locale.
    SELECT btrim(token, U&'\0009\000A\000B\000C\000D \0085\00A0\1680'
        || U&'\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A'
        || U&'\2028\2029\202F\205F\3000') AS name
    FROM string_to_table(c."group", ',') AS groups(token)
) g
CROSS JOIN LATERAL string_to_table(c.models, ',') AS m(model)
WHERE g.name <> '' AND m.model <> '';
