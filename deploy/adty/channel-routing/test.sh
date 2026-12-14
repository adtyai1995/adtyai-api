#!/usr/bin/env bash
# The only database used by this test is a new container with no network or host data.
set -euo pipefail
cd "$(dirname "$0")"
container=$(docker run --rm -d --network none --tmpfs /var/lib/postgresql \
    -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18.1 -c listen_addresses=)
trap 'docker stop -t 5 "$container" >/dev/null' EXIT
docker exec "$container" sh -ec '
    for i in $(seq 1 60); do
        if [ "$(head -n1 "$PGDATA/postmaster.pid" 2>/dev/null)" = 1 ] && pg_isready -q -U postgres; then exit 0; fi
        sleep 0.5
    done
    exit 1'
docker exec "$container" mkdir /tmp/routing
for script in *.sql lib; do docker cp "$script" "$container:/tmp/routing/"; done
sql() {
    docker exec -i -w /tmp/routing "$container" psql -X -qAt -v ON_ERROR_STOP=1 -U postgres -d postgres "$@"
}
expect_error() {
    local message=$1 output
    shift
    if output=$(sql "$@" 2>&1) || [[ $output != *"$message"* ]]; then
        printf 'Expected failure containing %s, got %s\n' "$message" "$output" >&2
        exit 1
    fi
}
sql <<'SQL'
SHOW server_version_num;
CREATE TABLE channels (id bigint PRIMARY KEY, status bigint, "group" varchar(64), models text,
    tag text, priority bigint DEFAULT 0, weight bigint DEFAULT 0, supply_cost_multiplier numeric);
CREATE TABLE abilities ("group" varchar(64), model varchar(255), channel_id bigint, enabled boolean,
    tag text, priority bigint DEFAULT 0, weight bigint DEFAULT 0, PRIMARY KEY ("group", model, channel_id));
CREATE INDEX idx_abilities_tag ON abilities(tag);
INSERT INTO channels VALUES (1,1,'default','a','x',8,10,0.7), (2,2,'vip','b',NULL,NULL,NULL,NULL);
INSERT INTO abilities VALUES ('default','a',1,true,'x',8,10), ('vip','b',2,false,NULL,0,0);
SQL
sql -f prepare.sql
sql <<'SQL'
DO $$ BEGIN
    ASSERT (SELECT is_nullable='YES' AND column_default IS NULL FROM information_schema.columns
        WHERE table_schema=current_schema() AND table_name='channels' AND column_name='channel_source');
    ASSERT (SELECT channel_source IS NULL AND supply_cost_multiplier=0.7 FROM channels WHERE id=1);
END $$;
SQL
expect_error 'cutover blocked' -f check.sql
expect_error 'cutover blocked' -f finalize.sql
header='id,old_source,old_cost,channel_source,supply_cost_multiplier'
for invalid in 'unknown,0' 'official_pool,-1' 'official_pool,0.0001' 'official_pool,NaN' 'official_pool,Infinity'; do
    printf '%s\n1,,0.7,%s\n' "$header" "$invalid" | expect_error 'check constraint' -f backfill.sql
done
printf '%s\n1,,0.9,official_pool,0\n2,,,upstream_relay,1\n' "$header" | expect_error 'disappeared or changed' -f backfill.sql
for i in 1 2; do
    printf '%s\n1,,0.7,official_pool,0.7\n' "$header" | sql -f backfill.sql
    sql -f prepare.sql -f check.sql
done
sql <<'SQL'
DO $$ BEGIN
    ASSERT (SELECT channel_source IS NULL AND supply_cost_multiplier IS NULL FROM channels WHERE id=2);
    ASSERT (SELECT priority=8 AND weight=10 FROM abilities WHERE channel_id=1);
END $$;
-- Old nodes may add a channel during backfill.
INSERT INTO channels (id,status,"group",models) VALUES (3,1,'default','a');
INSERT INTO abilities ("group",model,channel_id,enabled) VALUES ('default','a',3,true);
SQL
expect_error 'cutover blocked' -f check.sql
printf '%s\n3,,,upstream_relay,0\n' "$header" | sql -f backfill.sql
sql -f check.sql
# Equal counts with different IDs must fail. New edits can recreate abilities at legacy defaults.
sql -c 'UPDATE abilities SET channel_id=99 WHERE channel_id=3'
expect_error 'cutover blocked' -f check.sql
sql <<'SQL'
UPDATE channels SET "group"=' default, vip, vip ', models='a,b,,a', tag='edited' WHERE id=1;
UPDATE abilities SET priority=0, weight=0 WHERE channel_id=1;
INSERT INTO abilities ("group",model,channel_id,enabled) VALUES ('vip','gone',1,true);
UPDATE abilities SET enabled=true WHERE channel_id=2;
SQL
# A failed rebuild must leave the original mapping intact.
sql -c "ALTER TABLE abilities ADD CONSTRAINT no_new_model CHECK (model <> 'b') NOT VALID"
expect_error 'no_new_model' -f rollback.sql
sql -c 'ALTER TABLE abilities DROP CONSTRAINT no_new_model'
sql <<'SQL'
DO $$ BEGIN
    ASSERT EXISTS (SELECT FROM abilities WHERE channel_id=99);
    ASSERT (SELECT priority=0 AND weight=0 FROM abilities WHERE channel_id=1 AND model='a');
END $$;
SQL
sql -f rollback.sql -f rollback.sql -f check.sql
sql <<'SQL'
DO $$ BEGIN
    ASSERT (SELECT count(*)=6 FROM abilities);
    ASSERT (SELECT count(*)=4 FROM abilities WHERE channel_id=1 AND priority=8 AND weight=10 AND tag='edited' AND enabled);
    ASSERT (SELECT NOT enabled AND priority=0 AND weight=0 FROM abilities WHERE channel_id=2);
    ASSERT (SELECT enabled AND priority=0 AND weight=0 FROM abilities WHERE channel_id=3);
    ASSERT (SELECT channel_source='upstream_relay' AND supply_cost_multiplier=0 FROM channels WHERE id=3);
    ASSERT (SELECT priority IS NULL AND weight IS NULL FROM channels WHERE id=2);
END $$;
SQL
sql -f finalize.sql -f finalize.sql -f check.sql
expect_error 'does not exist' -f rollback.sql
expect_error 'duplicate key' -c "INSERT INTO abilities (\"group\",model,channel_id) VALUES ('vip','b',1)"
sql <<'SQL'
DO $$ BEGIN
    ASSERT NOT EXISTS (SELECT FROM information_schema.columns WHERE table_schema=current_schema()
        AND table_name IN ('channels','abilities') AND column_name IN ('priority','weight'));
    ASSERT to_regclass('idx_abilities_tag') IS NOT NULL;
    ASSERT (SELECT count(*)=6 FROM abilities);
    ASSERT (SELECT channel_source='official_pool' AND supply_cost_multiplier=0.7 FROM channels WHERE id=1);
END $$;
SQL
printf 'Channel migration and rollback passed.\n'
