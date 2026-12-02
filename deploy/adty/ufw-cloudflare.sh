#!/usr/bin/env bash
# 让 443 只对 Cloudflare 网段与可选香港边缘节点开放，保留 SSH。要 root。
# 用法：ufw-cloudflare.sh [网段列表文件]，列表一行一个网段，默认是 update-cloudflare-ips.sh 写的 /etc/adtyai/cloudflare-ips.txt。
# 只增删带「adtyai-cloudflare」和「adtyai-edge」备注的规则，别的规则不动。重复运行结果一样。
set -euo pipefail

SCRIPT_DIR="$(dirname "$(readlink -f "$0")")"
CIDR_VALIDATOR="${CIDR_VALIDATOR:-$SCRIPT_DIR/validate-public-cidrs.sh}"
CF_IP_LIST="${1:-${CF_IP_LIST:-/etc/adtyai/cloudflare-ips.txt}}"
EDGE_IP_LIST="${EDGE_IP_LIST:-/etc/adtyai/edge-ips.txt}"
SSH_PORT="${SSH_PORT:-22}"
TAG="adtyai-cloudflare"
EDGE_TAG="adtyai-edge"

[ -s "$CF_IP_LIST" ] || {
    echo "ufw-cloudflare: 网段列表 $CF_IP_LIST 不存在或是空的，先跑 update-cloudflare-ips.sh" >&2
    exit 1
}

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

validate_public_cidrs() {
    local file="$1" min_v4="$2" min_v6="$3"
    bash "$CIDR_VALIDATOR" any "$file" "$min_v4" "$min_v6"
}

# Match ufw's own address normalization (/32 -> bare IPv4, /128 -> bare IPv6,
# compressed lowercase IPv6, canonical network address) so diffing `ufw show added`
# never deletes freshly added /32, /128, or non-canonical CIDR rules.
normalize_ufw_cidr() {
    python3 - "$1" <<'PY'
import ipaddress, sys
raw = sys.argv[1].strip()
try:
    net = ipaddress.ip_network(raw, strict=False)
except ValueError:
    print(raw)
    sys.exit(0)
if (net.version == 4 and net.prefixlen == 32) or (net.version == 6 and net.prefixlen == 128):
    print(str(net.network_address))
else:
    print(str(net))
PY
}

tr -d '\r' <"$CF_IP_LIST" | awk '{ gsub(/#.*/, ""); gsub(/^[ \t]+|[ \t]+$/, "") } $0 != "" && !seen[$0]++' >"$work/cf"
mapfile -t wanted <"$work/cf"
[ "${#wanted[@]}" -gt 0 ] || {
    echo "ufw-cloudflare: 网段列表 $CF_IP_LIST 里没有网段" >&2
    exit 1
}
bad_cf="$(validate_public_cidrs "$work/cf" 8 16)"
if [ -n "$bad_cf" ]; then
    echo "ufw-cloudflare: Cloudflare 网段列表包含非法、非公网或过宽掩码地址：$bad_cf" >&2
    exit 1
fi

: >"$work/edge"
if [ -f "$EDGE_IP_LIST" ]; then
    tr -d '\r' <"$EDGE_IP_LIST" | awk '{ gsub(/#.*/, ""); gsub(/^[ \t]+|[ \t]+$/, "") } $0 != "" && !seen[$0]++' >"$work/edge"
    # 与 update-edge-ips.sh 保持一致：拒绝 0.0.0.0/0、::/0、私网/保留及过宽掩码（IPv4 >= /24、IPv6 >= /48）或非 CIDR 行。
    bad_edge="$(validate_public_cidrs "$work/edge" 24 48)"
    if [ -n "$bad_edge" ]; then
        echo "ufw-cloudflare: 边缘节点列表包含非法、非公网或过宽掩码地址：$bad_edge" >&2
        exit 1
    fi
fi
mapfile -t wanted_edge <"$work/edge"

declare -A is_wanted=()
wanted_norm=()
for cidr in "${wanted[@]}"; do
    norm="$(normalize_ufw_cidr "$cidr")"
    if [ -z "${is_wanted[$norm]:-}" ]; then
        is_wanted["$norm"]=1
        wanted_norm+=("$norm")
    fi
done

# 先放行 SSH 再启用 ufw，不会把自己锁在外面
ufw allow "$SSH_PORT/tcp" comment "ssh"
ufw default deny incoming
ufw default allow outgoing

for cidr in "${wanted_norm[@]}"; do
    ufw allow proto tcp from "$cidr" to any port 443 comment "$TAG" >/dev/null
done

# Cloudflare 撤掉的网段：删掉我们以前加的规则。ufw show added 的行形如
#   ufw allow proto tcp from 173.245.48.0/20 to any port 443 comment 'adtyai-cloudflare'
while read -r cidr; do
    [ -n "$cidr" ] || continue
    norm="$(normalize_ufw_cidr "$cidr")"
    if [ -z "${is_wanted[$norm]:-}" ]; then
        ufw delete allow proto tcp from "$cidr" to any port 443 >/dev/null
        echo "ufw-cloudflare: 删除已不在列表里的网段 $cidr"
    fi
done < <(ufw show added | awk -v tag="'$TAG'" '$0 ~ tag && $2 == "allow" { for (i = 1; i < NF; i++) if ($i == "from") print $(i + 1) }')

# 同步可选的大陆自建边缘节点 IP 白名单（使用独立备注 adtyai-edge，互不覆盖）。
declare -A is_wanted_edge=()
edge_count=0
for cidr in "${wanted_edge[@]}"; do
    [ -n "$cidr" ] || continue
    norm="$(normalize_ufw_cidr "$cidr")"
    if [ -z "${is_wanted_edge[$norm]:-}" ]; then
        is_wanted_edge["$norm"]=1
        ufw allow proto tcp from "$norm" to any port 443 comment "$EDGE_TAG" >/dev/null
        edge_count=$((edge_count + 1))
    fi
done
while read -r cidr; do
    [ -n "$cidr" ] || continue
    norm="$(normalize_ufw_cidr "$cidr")"
    if [ -z "${is_wanted_edge[$norm]:-}" ]; then
        ufw delete allow proto tcp from "$cidr" to any port 443 >/dev/null
        echo "ufw-cloudflare: 删除已不在边缘列表里的地址 $cidr"
    fi
done < <(ufw show added | awk -v tag="'$EDGE_TAG'" '$0 ~ tag && $2 == "allow" { for (i = 1; i < NF; i++) if ($i == "from") print $(i + 1) }')

ufw --force enable >/dev/null

# 别的规则如果对所有地址开了 443（比如 ufw allow 'Nginx Full'、ufw allow 443），只放行 Cloudflare 就没有意义了。
# 这类规则不是本脚本加的，只提醒，不删。
status="$(ufw status)"
open_to_all="$(printf '%s\n' "$status" | grep -E '(^|[^0-9])443([^0-9]|$)|Nginx (Full|HTTPS)' | grep -v "$TAG" | grep -v "$EDGE_TAG" | grep 'Anywhere' || true)"
if [ -n "$open_to_all" ]; then
    echo "ufw-cloudflare: 警告：还有对所有地址开放 443 的规则，请用 ufw status numbered 查看并删掉" >&2
fi

echo "ufw-cloudflare: 443 放行 ${#wanted[@]} 个 Cloudflare 网段与 ${edge_count} 个边缘节点地址，SSH 端口 $SSH_PORT 保持放行"
