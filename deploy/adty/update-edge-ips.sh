#!/usr/bin/env bash
# 读取 /etc/adtyai/edge-ips.txt，严格公网 CIDR 校验全部通过后再生成源站 Nginx 边缘节点配置与刷新 ufw 规则。
# 文件为空或不存在时生成空的 Nginx include 文件并清掉所有带 adtyai-edge 备注的 ufw 规则。
set -euo pipefail

SCRIPT_DIR="$(dirname "$(readlink -f "$0")")"
CIDR_VALIDATOR="${CIDR_VALIDATOR:-$SCRIPT_DIR/validate-public-cidrs.sh}"
EDGE_IP_LIST="${1:-${EDGE_IP_LIST:-/etc/adtyai/edge-ips.txt}}"
CF_IP_LIST="${CF_IP_LIST:-/etc/adtyai/cloudflare-ips.txt}"
NGINX_REALIP_INCLUDE="${NGINX_REALIP_INCLUDE:-/etc/nginx/adty-edge-ips.conf}"
NGINX_GEO_INCLUDE="${NGINX_GEO_INCLUDE:-/etc/nginx/adty-edge-geo.conf}"
NGINX_ALLOW_INCLUDE="${NGINX_ALLOW_INCLUDE:-/etc/nginx/adty-edge-allow.conf}"
NGINX_BIN="${NGINX_BIN:-nginx}"
UFW_SCRIPT="${UFW_SCRIPT:-$SCRIPT_DIR/ufw-cloudflare.sh}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail() {
    echo "update-edge-ips: $*，保留旧文件" >&2
    exit 1
}

: >"$work/list"
if [ -f "$EDGE_IP_LIST" ]; then
    tr -d '\r' <"$EDGE_IP_LIST" | awk '{ gsub(/#.*/, ""); gsub(/^[ \t]+|[ \t]+$/, "") } $0 != "" && !seen[$0]++' >"$work/list"
fi

# 与 ufw-cloudflare.sh 复用同一套 Python ipaddress 严格公网校验（拒绝私网/回环/保留/非全局/::/16 及过宽掩码）。
bad="$(bash "$CIDR_VALIDATOR" any "$work/list" 24 48)"
[ -z "$bad" ] || fail "边缘节点列表包含非法、非公网或过宽掩码地址：$bad"

# 确保防火墙刷新脚本存在（禁止因缺少可执行权限而静默跳过 UFW 同步）。
[ -f "$UFW_SCRIPT" ] || fail "找不到 UFW 防火墙脚本：$UFW_SCRIPT"

# 若存在 Cloudflare 列表，提前校验避免 Nginx 与 UFW 状态分裂。
if [ -s "$CF_IP_LIST" ]; then
    tr -d '\r' <"$CF_IP_LIST" | awk '{ gsub(/#.*/, ""); gsub(/^[ \t]+|[ \t]+$/, "") } $0 != "" && !seen[$0]++' >"$work/cf"
    bad_cf="$(bash "$CIDR_VALIDATOR" any "$work/cf" 8 16)"
    [ -z "$bad_cf" ] || fail "Cloudflare 列表 $CF_IP_LIST 包含非法、非公网或过宽掩码地址：$bad_cf"
fi

{
    echo "# 由 update-edge-ips.sh 生成，不要手工改。来源：$EDGE_IP_LIST"
    awk '{ print "set_real_ip_from " $0 ";" }' "$work/list"
} >"$work/realip.conf"

if [ -s "$work/list" ]; then
    {
        echo "# 由 update-edge-ips.sh 生成，不要手工改。来源：$EDGE_IP_LIST"
        awk '{ print $0 " 1;" }' "$work/list"
    } >"$work/geo.conf"
else
    : >"$work/geo.conf"
fi

{
    echo "# 由 update-edge-ips.sh 生成，不要手工改。来源：$EDGE_IP_LIST"
    awk '{ print "allow " $0 ";" }' "$work/list"
} >"$work/allow.conf"

replace_file() {
    local src="$1" dest="$2"
    mkdir -p "$(dirname "$dest")"
    cp "$src" "$dest.new"
    chmod 644 "$dest.new"
    mv -f "$dest.new" "$dest"
}

changed=0
if ! cmp -s "$work/realip.conf" "$NGINX_REALIP_INCLUDE" 2>/dev/null \
    || ! cmp -s "$work/geo.conf" "$NGINX_GEO_INCLUDE" 2>/dev/null \
    || ! cmp -s "$work/allow.conf" "$NGINX_ALLOW_INCLUDE" 2>/dev/null; then
    changed=1
fi

if [ "$changed" = 1 ]; then
    [ -f "$NGINX_REALIP_INCLUDE" ] && cp -p "$NGINX_REALIP_INCLUDE" "$work/realip.old"
    [ -f "$NGINX_GEO_INCLUDE" ] && cp -p "$NGINX_GEO_INCLUDE" "$work/geo.old"
    [ -f "$NGINX_ALLOW_INCLUDE" ] && cp -p "$NGINX_ALLOW_INCLUDE" "$work/allow.old"
    replace_file "$work/realip.conf" "$NGINX_REALIP_INCLUDE"
    replace_file "$work/geo.conf" "$NGINX_GEO_INCLUDE"
    replace_file "$work/allow.conf" "$NGINX_ALLOW_INCLUDE"
    if ! "$NGINX_BIN" -t -q; then
        if [ -f "$work/realip.old" ]; then mv -f "$work/realip.old" "$NGINX_REALIP_INCLUDE"; else rm -f "$NGINX_REALIP_INCLUDE"; fi
        if [ -f "$work/geo.old" ]; then mv -f "$work/geo.old" "$NGINX_GEO_INCLUDE"; else rm -f "$NGINX_GEO_INCLUDE"; fi
        if [ -f "$work/allow.old" ]; then mv -f "$work/allow.old" "$NGINX_ALLOW_INCLUDE"; else rm -f "$NGINX_ALLOW_INCLUDE"; fi
        fail "nginx -t 校验未通过"
    fi
    systemctl reload nginx 2>/dev/null || "$NGINX_BIN" -s reload
    echo "update-edge-ips: 已更新 Nginx 边缘节点白名单（共 $(wc -l <"$work/list") 个）"
else
    echo "update-edge-ips: 边缘节点列表无变化（共 $(wc -l <"$work/list") 个）"
fi

EDGE_IP_LIST="$EDGE_IP_LIST" bash "$UFW_SCRIPT"
