-- Match Channel.ValidateRoutingConfiguration, including explicit zero.
CREATE OR REPLACE FUNCTION pg_temp.valid_channel_source(source text)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT (source IN ('official_pool', 'upstream_relay')) IS TRUE;
$$;

CREATE OR REPLACE FUNCTION pg_temp.valid_channel_cost(cost numeric)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT cost IS NOT NULL AND cost >= 0 AND cost < 'Infinity'::numeric
        AND cost = trunc(cost, 3) AND pg_input_is_valid(cost::text, 'double precision');
$$;
