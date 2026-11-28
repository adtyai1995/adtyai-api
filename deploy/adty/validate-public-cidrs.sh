#!/usr/bin/env bash
# 严格校验纯公网 IP/CIDR 列表（供 ufw-cloudflare.sh、update-cloudflare-ips.sh、update-edge-ips.sh 共用）。
# 用法：validate-public-cidrs.sh <family: 4|6|any> <file> <min_v4_prefix> <min_v6_prefix>
# 全部合法时无输出且退出 0；若存在任意非法、私网、回环、链路本地、保留、非全局或掩码过宽条目，
# 打印第一条不合法内容到 stdout 并退出 0（方便调用方以 bad="$(...)" 捕获并报错）。
set -euo pipefail

family="${1:?family (4|6|any) required}"
file="${2:?cidr file required}"
min_v4="${3:?min IPv4 prefixlen required}"
min_v6="${4:?min IPv6 prefixlen required}"

python3 - "$family" "$file" "$min_v4" "$min_v6" <<'PY'
import ipaddress
import sys

family, path, min_v4, min_v6 = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
if family not in ("4", "6", "any"):
    raise SystemExit(f"validate-public-cidrs: invalid family {family!r}")

with open(path, "r", encoding="utf-8") as fh:
    for raw in fh:
        line = raw.strip()
        if not line:
            continue
        try:
            net = ipaddress.ip_network(line, strict=False)
        except ValueError:
            print(line)
            sys.exit(0)
        if family == "4" and net.version != 4:
            print(line)
            sys.exit(0)
        if family == "6" and net.version != 6:
            print(line)
            sys.exit(0)
        # 严格拒绝非公网、私网、回环、链路本地、组播、未指定、保留段以及 ::/16 等全零起始段。
        if (
            not net.is_global
            or net.is_private
            or net.is_loopback
            or net.is_link_local
            or net.is_multicast
            or net.is_unspecified
            or net.is_reserved
            or (net.version == 6 and net.network_address == ipaddress.IPv6Address("::"))
        ):
            print(line)
            sys.exit(0)
        # 逐端核验首尾地址均为公网全局地址，防止宽网段部分重叠私网/保留区间。
        for boundary in (net.network_address, net.broadcast_address):
            if (
                not boundary.is_global
                or boundary.is_private
                or boundary.is_loopback
                or boundary.is_link_local
                or boundary.is_multicast
                or boundary.is_unspecified
                or boundary.is_reserved
            ):
                print(line)
                sys.exit(0)
        if (net.version == 4 and net.prefixlen < min_v4) or (net.version == 6 and net.prefixlen < min_v6):
            print(line)
            sys.exit(0)
PY
