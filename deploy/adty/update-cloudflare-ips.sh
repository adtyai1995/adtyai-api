#!/usr/bin/env bash
# 下载 Cloudflare 的网段，严格公网 CIDR 校验全部通过后再更新 Nginx 的 set_real_ip_from 列表与 ufw 规则（任务 10.1）。
# 每周跑一次，要 root（cron 见 docs/adty/deploy.md）。
# 下载失败、任一 CIDR 校验不过或 nginx -t 不过：保留旧文件，不 reload，不改写 UFW，退出码非 0。
set -euo pipefail

SCRIPT_DIR="$(dirname "$(readlink -f "$0")")"
CIDR_VALIDATOR="${CIDR_VALIDATOR:-$SCRIPT_DIR/validate-public-cidrs.sh}"
CF_IPV4_URL="${CF_IPV4_URL:-https://www.cloudflare.com/ips-v4}"
CF_IPV6_URL="${CF_IPV6_URL:-https://www.cloudflare.com/ips-v6}"
# nginx.conf 里 include 的文件
NGINX_INCLUDE="${NGINX_INCLUDE:-/etc/nginx/cloudflare-ips.conf}"
# 一行一个网段的纯列表，交给 ufw-cloudflare.sh
CF_IP_LIST="${CF_IP_LIST:-/etc/adtyai/cloudflare-ips.txt}"
EDGE_IP_LIST="${EDGE_IP_LIST:-/etc/adtyai/edge-ips.txt}"
NGINX_BIN="${NGINX_BIN:-nginx}"
UFW_SCRIPT="${UFW_SCRIPT:-$SCRIPT_DIR/ufw-cloudflare.sh}"
# 网段数量的下限，防止拿到一个只剩几行的残缺列表。Cloudflare 目前是 15 个 IPv4、7 个 IPv6。
MIN_IPV4="${MIN_IPV4:-5}"
MIN_IPV6="${MIN_IPV6:-3}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail() {
    echo "update-cloudflare-ips: $*，保留旧文件" >&2
    exit 1
}

# 下载并整理成一行一个网段：去掉 \r 和首尾空白，丢掉空行和重复行。
# Cloudflare 的两个文件结尾都没有换行；awk 照样处理最后一行，而且每行输出都带换行。
fetch_list() {
    local url="$1" out="$2"
    curl -fsS --connect-timeout 10 --max-time 30 --retry 3 "$url" -o "$work/raw" || fail "下载 $url 失败"
    tr -d '\r' <"$work/raw" | awk '{ gsub(/^[ \t]+|[ \t]+$/, "") } $0 != "" && !seen[$0]++' >"$out"
}

fetch_list "$CF_IPV4_URL" "$work/v4"
fetch_list "$CF_IPV6_URL" "$work/v6"

# 与 ufw-cloudflare.sh 复用同一套 Python ipaddress 严格公网校验，杜绝私网/保留/::/16 放行导致 Nginx 与 UFW 状态分裂。
for family in 4 6; do
    bad="$(bash "$CIDR_VALIDATOR" "$family" "$work/v$family" 8 16)"
    [ -z "$bad" ] || fail "IPv$family 列表包含非法、非公网或过宽掩码地址：$bad"
done

# 若已配置边缘节点列表，同样在改动 Nginx 前预检，避免 Nginx 已 reload 但后续 ufw-cloudflare.sh 失败导致状态分裂。
if [ -f "$EDGE_IP_LIST" ]; then
    tr -d '\r' <"$EDGE_IP_LIST" | awk '{ gsub(/#.*/, ""); gsub(/^[ \t]+|[ \t]+$/, "") } $0 != "" && !seen[$0]++' >"$work/edge"
    bad_edge="$(bash "$CIDR_VALIDATOR" any "$work/edge" 24 48)"
    [ -z "$bad_edge" ] || fail "边缘节点列表 $EDGE_IP_LIST 包含非法、非公网或过宽掩码地址：$bad_edge"
fi

count_v4="$(wc -l <"$work/v4")"
count_v6="$(wc -l <"$work/v6")"
[ "$count_v4" -ge "$MIN_IPV4" ] || fail "IPv4 只有 $count_v4 个网段，少于 $MIN_IPV4"
[ "$count_v6" -ge "$MIN_IPV6" ] || fail "IPv6 只有 $count_v6 个网段，少于 $MIN_IPV6"

cat "$work/v4" "$work/v6" >"$work/list"
{
    echo "# 由 update-cloudflare-ips.sh 生成，不要手工改。来源：$CF_IPV4_URL、$CF_IPV6_URL"
    awk '{ print "set_real_ip_from " $0 ";" }' "$work/list"
} >"$work/include"

# 先在同一目录写临时文件再 mv，替换是原子的
replace_file() {
    local src="$1" dest="$2"
    mkdir -p "$(dirname "$dest")"
    cp "$src" "$dest.new"
    chmod 644 "$dest.new"
    mv -f "$dest.new" "$dest"
}

if cmp -s "$work/include" "$NGINX_INCLUDE"; then
    echo "update-cloudflare-ips: 网段没有变化（IPv4 $count_v4 个，IPv6 $count_v6 个）"
else
    had_old=0
    if [ -f "$NGINX_INCLUDE" ]; then
        cp -p "$NGINX_INCLUDE" "$work/include.old"
        had_old=1
    fi
    replace_file "$work/include" "$NGINX_INCLUDE"
    if ! "$NGINX_BIN" -t -q; then
        if [ "$had_old" = 1 ]; then
            mv -f "$work/include.old" "$NGINX_INCLUDE"
        else
            rm -f "$NGINX_INCLUDE"
        fi
        fail "nginx -t 没有通过"
    fi
    "$NGINX_BIN" -s reload
    echo "update-cloudflare-ips: 已更新 Nginx（IPv4 $count_v4 个，IPv6 $count_v6 个）"
fi

replace_file "$work/list" "$CF_IP_LIST"
"$UFW_SCRIPT" "$CF_IP_LIST"
