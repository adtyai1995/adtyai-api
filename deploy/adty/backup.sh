#!/usr/bin/env bash
# 每天备份 PostgreSQL（pg_dump）和 /data 卷（返佣收款码、打款凭证等上传文件），同步到异地成功后本机按 KEEP_DAYS 清理超期备份。
# 要 root（读 data 目录、执行 docker）、宿主机 python3/libpq5/flock。cron 和恢复方法见 docs/adty/deploy.md。
#   BACKUP_REMOTE    另一台机器上的 rsync 目标，比如 backup@10.0.0.2:/srv/backup/adtyai/。必须设：没有异地备份时本机备份照做且保留旧备份，但退出码非 0。
#   DEPLOY_DIR       docker-compose.yml 和 data 目录所在的目录，默认是本脚本所在的目录。
#   BACKUP_DIR       本机备份目录，默认 /var/backups/adtyai。
#   BACKUP_LOCK_FILE 防重入锁文件路径，默认 /var/lock/adtyai-backup.lock。
#   KEEP_DAYS        本机保留天数，默认 14。
set -euo pipefail

DEPLOY_DIR="${DEPLOY_DIR:-$(dirname "$(readlink -f "$0")")}"
DATA_DIR="${DATA_DIR:-$DEPLOY_DIR/data}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/adtyai}"
BACKUP_LOCK_FILE="${BACKUP_LOCK_FILE:-/var/lock/adtyai-backup.lock}"
KEEP_DAYS="${KEEP_DAYS:-14}"
BACKUP_REMOTE="${BACKUP_REMOTE:-}"
BACKUP_KEYS_CERT="${BACKUP_KEYS_CERT:?set the offline recovery public certificate path}"
BACKUP_KEYS_DIR="${BACKUP_KEYS_DIR:-/var/backups/adtyai-keys}"
BACKUP_KEYS_REMOTE="${BACKUP_KEYS_REMOTE:-}"
if [ "$(realpath -m "$BACKUP_KEYS_DIR")" = "$(realpath -m "$BACKUP_DIR")" ]; then
    echo "backup: recovery key packages must use a separate backup directory" >&2
    exit 1
fi

case "$KEEP_DAYS" in
    '' | *[!0-9]* | 0)
        echo "backup: KEEP_DAYS 必须是正整数" >&2
        exit 1
        ;;
esac

# 备份里有用户数据和渠道密钥，只给 root 读
umask 077
mkdir -p "$BACKUP_DIR" "$(dirname "$BACKUP_LOCK_FILE")"
mkdir -p "$BACKUP_KEYS_DIR"

# 进程级防重入锁，避免上一次备份尚未完成时 cron 再次触发导致并发覆盖或资源争抢。
exec 9>"$BACKUP_LOCK_FILE"
if ! flock -n 9; then
    echo "backup: 另一个备份任务正在运行（锁文件：$BACKUP_LOCK_FILE），跳过本次执行" >&2
    exit 1
fi

stamp="$(TZ=Asia/Shanghai date +%Y%m%d-%H%M%S)"
dump="$BACKUP_DIR/adtyai-db-$stamp.dump"
archive="$BACKUP_DIR/adtyai-data-$stamp.tar.gz"
log_dump="$BACKUP_DIR/adtyai-logdb-$stamp.dump"
key_package="$BACKUP_KEYS_DIR/adtyai-keys-$stamp.cms"

# Only the public recovery certificate belongs on this host. The private key
# must remain offline, separate from the database backup destination.
python3 "$DEPLOY_DIR/backup_keys.py" backup --deploy-dir "$DEPLOY_DIR" \
    --certificate "$BACKUP_KEYS_CERT" --output "$key_package"

trap 'rm -f "$dump.partial" "$log_dump.partial" "$archive.partial"' EXIT

# 先让运行中的 API 把持久化待刷额度折入主余额；失败不得继续备份。
flush_url="${ADTY_FLUSH_URL:-http://127.0.0.1:3000/api/adty/internal/flush-batch}"
if [ "${ADTY_FLUSH_TOKEN+x}" != x ]; then
    if ! token_output="$(docker compose -f "$DEPLOY_DIR/docker-compose.yml" exec -T adtyai-api \
        sh -c 'printenv ADTY_FLUSH_TOKEN || exit; printf "."' 2>/dev/null)"; then
        echo "backup: cannot read ADTY_FLUSH_TOKEN from running API container" >&2
        exit 1
    fi
    ADTY_FLUSH_TOKEN="${token_output%.}"
    ADTY_FLUSH_TOKEN="${ADTY_FLUSH_TOKEN%$'\n'}"
fi
case "$ADTY_FLUSH_TOKEN" in
    ''|*$'\r'*|*$'\n'*)
        echo "backup: ADTY_FLUSH_TOKEN must be a non-empty single line" >&2
        exit 1
        ;;
esac
flush_response="$(
    printf 'X-Adty-Flush-Token: %s\n' "$ADTY_FLUSH_TOKEN" |
        curl -fsS --connect-timeout 10 --max-time 60 -X POST --header @- -w $'\n%{http_code}' "$flush_url"
)"
flush_http_code="${flush_response##*$'\n'}"
flush_body="${flush_response%$'\n'*}"
if [ "$flush_http_code" != "200" ] || ! python3 -c '
import json, sys
try:
    payload = json.load(sys.stdin)
except Exception:
    sys.exit(1)
data = payload.get("data") if isinstance(payload, dict) else None
if not (isinstance(payload, dict) and payload.get("success") is True and isinstance(data, dict) and data.get("flushed") is True):
    sys.exit(1)
' <<<"$flush_body"; then
    echo "backup: flush-batch returned unexpected response (HTTP ${flush_http_code:-unknown})" >&2
    exit 1
fi

# 从实际运行的 API 读取连接，不能假设主库/日志库就是 compose 的默认库。
sql_dsn=$(docker compose -f "$DEPLOY_DIR/docker-compose.yml" exec -T adtyai-api \
    sh -c 'printf "%s" "$SQL_DSN"')
log_sql_dsn=$(docker compose -f "$DEPLOY_DIR/docker-compose.yml" exec -T adtyai-api \
    sh -c 'printf "%s" "${LOG_SQL_DSN:-}"')
if [ -z "$sql_dsn" ]; then
    echo 'backup: running API has no SQL_DSN' >&2
    exit 1
fi

dump_database() {
    local connection=$1 destination=$2
    # 兼容应用 pgx 的客户端/服务器参数，再由 libpq 验证连接并分离密码。
    # Python 输出带 shell 引号的脚本，只经 stdin 传入，不放进进程参数。
    python3 "$DEPLOY_DIR/backup_dsn.py" dump 3<<<"$connection" |
        docker compose -f "$DEPLOY_DIR/docker-compose.yml" exec -T postgres sh -s >"$destination.partial"
    docker compose -f "$DEPLOY_DIR/docker-compose.yml" exec -T postgres pg_restore --list <"$destination.partial" >/dev/null
}

query_database_identity() {
    local connection=$1
    python3 "$DEPLOY_DIR/backup_dsn.py" identity 3<<<"$connection" |
        docker compose -f "$DEPLOY_DIR/docker-compose.yml" exec -T postgres sh -s
}

dump_database "$sql_dsn" "$dump"
backup_files=("$dump" "$archive")
if [ -n "$log_sql_dsn" ]; then
    set +e
    python3 "$DEPLOY_DIR/backup_dsn.py" same 3<<<"$sql_dsn" 4<<<"$log_sql_dsn"
    same_dsn_rc=$?
    set -e
    if [ "$same_dsn_rc" -eq 2 ]; then
        echo "backup: failed to compare SQL_DSN and LOG_SQL_DSN" >&2
        exit 1
    fi
    if [ "$same_dsn_rc" -ne 0 ]; then
        primary_identity="$(query_database_identity "$sql_dsn")"
        log_identity="$(query_database_identity "$log_sql_dsn")"
        if [ "$primary_identity" != "$log_identity" ]; then
            dump_database "$log_sql_dsn" "$log_dump"
            backup_files+=("$log_dump")
        else
            echo "backup: LOG_SQL_DSN resolves to the same physical database as SQL_DSN ($primary_identity); skipping duplicate dump"
        fi
    else
        echo "backup: LOG_SQL_DSN targets the same database as SQL_DSN; skipping duplicate dump"
    fi
fi

data_base="$(basename "$DATA_DIR")"
tar -czf "$archive.partial" \
    --exclude='./cache' \
    --exclude='cache' \
    --exclude="${data_base}/cache" \
    -C "$(dirname "$DATA_DIR")" "$data_base"
# 导出和校验全部成功后，先原子发布本次备份文件。
for backup_file in "${backup_files[@]}"; do
    mv "$backup_file.partial" "$backup_file"
    echo "backup: $backup_file（$(du -h "$backup_file" | cut -f1)）"
done

if [ -z "$BACKUP_REMOTE" ]; then
    echo "backup: 没有设 BACKUP_REMOTE，本次未执行异地备份，保留本地历史备份不清理" >&2
    exit 1
fi
# Validate both destinations before either transfer. Normalize SSH identity and
# path so /dir, /dir/ and /dir/. cannot bypass separate storage checks.
if ! python3 "$DEPLOY_DIR/backup_keys.py" validate-remotes \
    --database "$BACKUP_REMOTE" --keys "$BACKUP_KEYS_REMOTE"; then
    echo "backup: set valid separate remote targets; preserving all local backups" >&2
    exit 1
fi
# 不带 --delete：本机的备份被删或被改坏时，另一台机器上的旧备份还在。那边的保留期在那台机器上自己清理。
rsync -a "${backup_files[@]}" "$BACKUP_REMOTE"
rsync -a "$key_package" "$BACKUP_KEYS_REMOTE"
echo "backup: 已同步到 $BACKUP_REMOTE"

# 仅在本次备份成功写入且异地 rsync 成功后，再清理本机超过保留天数的三类归档，防止异地故障期间提前删空本地历史备份。
# -mtime +N 是满 N+1 天，所以用 KEEP_DAYS-1。
find "$BACKUP_DIR" -maxdepth 1 -type f \( -name 'adtyai-db-*.dump' -o -name 'adtyai-logdb-*.dump' -o -name 'adtyai-data-*.tar.gz' \) \
    -mtime +"$((KEEP_DAYS - 1))" -print -delete
find "$BACKUP_KEYS_DIR" -maxdepth 1 -type f -name 'adtyai-keys-*.cms' \
    -mtime +"$((KEEP_DAYS - 1))" -print -delete
