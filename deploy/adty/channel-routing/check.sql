\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ;
\ir lib/pg18.sql
\ir lib/readiness.sql
-- Keep only the report, including when run in an existing psql session.
ROLLBACK;
\echo Channel readiness check passed.
