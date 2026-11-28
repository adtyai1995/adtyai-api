#!/usr/bin/env bash
# 输出根 Go 模块待测试的包模式列表（覆盖根包 `.` 及全部含 Go 源码的顶层目录，
# 自动跳过独立子模块如 relaykit/ 及前端/文档/node_modules 目录），作为 makefile、
# scripts/adty/check.sh 与 .github/workflows/reusable-checks.yml 的单一真相源。
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$repo_root"

packages=()
shopt -s nullglob
root_go=(*.go)
if [ "${#root_go[@]}" -gt 0 ]; then
  packages+=(.)
fi

for dir in */; do
  name="${dir%/}"
  case "$name" in
    .* | web | docs-site | deploy | docs | scripts | node_modules | dist | build)
      continue
      ;;
  esac
  # 跳过拥有独立 go.mod 的子模块（如 relaykit/，由各自独立步骤测试）
  if [ -f "$name/go.mod" ]; then
    continue
  fi
  if find "$name" -maxdepth 4 -name '*.go' -print -quit | grep -q .; then
    packages+=("./$name/...")
  fi
done

printf '%s\n' "${packages[@]}"
