#!/usr/bin/env bash
# adtyai-api 本地检查，每个任务结束前运行。
# 默认拒绝在 WSL 的 /mnt 挂载目录下运行（防止把 Linux 构建产物写入 Windows 盘）；如需显式跳过，设 ADTY_ALLOW_MNT=1。
# 用法：
#   bash scripts/adty/check.sh             完整门禁（后端 + 前端 + 文档站 + 单测）
#   bash scripts/adty/check.sh --backend   跑根模块与 relaykit 的 go vet、go build、go test 和脚本单测
#   bash scripts/adty/check.sh --frontend  只跑 plugins、web 的 install、typecheck、build、lint、i18n、copyright、vitest
#   bash scripts/adty/check.sh --docs      只跑 docs-site 构建与 doc-refs --strict
#   bash scripts/adty/check.sh --test      只跑 Go、Node、Python 和前端 Vitest 单测
#   bash scripts/adty/check.sh --skip-tests  跳过单测（仍执行全部编译、lint 与静态检查）
set -euo pipefail

usage() {
  echo "用法：bash scripts/adty/check.sh [--backend | --frontend | --docs | --test] [--skip-tests]" >&2
  exit 2
}

run_backend=1
run_frontend=1
run_docs=1
run_tests=1
tests_only=0
scope_selected=0

for arg in "$@"; do
  case "$arg" in
    --backend)
      if [ "$scope_selected" -eq 1 ]; then usage; fi
      run_backend=1
      run_frontend=0
      run_docs=0
      scope_selected=1
      ;;
    --frontend)
      if [ "$scope_selected" -eq 1 ]; then usage; fi
      run_backend=0
      run_frontend=1
      run_docs=0
      scope_selected=1
      ;;
    --docs)
      if [ "$scope_selected" -eq 1 ]; then usage; fi
      run_backend=0
      run_frontend=0
      run_docs=1
      scope_selected=1
      ;;
    --test)
      if [ "$scope_selected" -eq 1 ]; then usage; fi
      run_backend=1
      run_frontend=1
      run_docs=0
      tests_only=1
      scope_selected=1
      ;;
    --skip-tests)
      run_tests=0
      ;;
    *)
      usage
      ;;
  esac
done

if [ "$tests_only" -eq 1 ] && [ "$run_tests" -eq 0 ]; then
  usage
fi

step() {
  printf '\n==> %s\n' "$*"
}

# 脚本在 scripts/adty/ 下，仓库根目录在上两级
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

# 在 /mnt 下跑会把 web/dist 占位和 node_modules 写进 Windows 盘，默认在写文件前拒绝；
# 按实际路径判断，经符号链接进来的也算。设 ADTY_ALLOW_MNT=1 可显式覆盖此保护。
repo_root=$(pwd -P)
if [ "${ADTY_ALLOW_MNT:-0}" != "1" ]; then
  case "$repo_root" in
    /mnt | /mnt/*)
      echo "check.sh: 仓库目录 $repo_root 在 /mnt 下（Windows 挂载盘），默认拒绝在此处写入依赖与构建产物。" >&2
      echo "check.sh: 请在 Linux 本地文件系统或 WSL 独立副本目录中运行；如确需在此目录运行，请设置 ADTY_ALLOW_MNT=1。" >&2
      exit 1
      ;;
  esac
fi

# 检查所需工具位置与版本；在 WSL 中默认拒绝指向 /mnt/c/* 的 Windows 版工具（设 ADTY_ALLOW_MNT=1 可覆盖）。
# 可通过 ADTY_CHECK_TOOLS 自定义待检查的工具列表，默认覆盖脚本实际调用的核心工具。
step "工具位置和版本"
read -r -a check_tools <<< "${ADTY_CHECK_TOOLS:-git go bun node make}"
for tool in "${check_tools[@]}"; do
  tool_path=$(command -v "$tool") || {
    echo "check.sh: 找不到 $tool" >&2
    exit 1
  }
  if [ "${ADTY_ALLOW_MNT:-0}" != "1" ]; then
    for p in "$tool_path" "$(readlink -f "$tool_path")"; do
      case "$p" in
        /mnt/c/*)
          echo "check.sh: $tool 在 /mnt/c 下（$p），是 Windows 版；请安装 Linux 版并让它排在 PATH 前面（或设 ADTY_ALLOW_MNT=1 跳过）" >&2
          exit 1
          ;;
      esac
    done
  fi
  if [ "$tool" = go ]; then
    version=$(go version)
  else
    version=$("$tool" --version)
  fi
  # 多行的版本信息只取第一行
  printf '%-5s %s  (%s)\n' "$tool" "${version%%$'\n'*}" "$tool_path"
done

# main.go 用 go:embed 嵌入 web/dist 和 web/dist/index.html，web/dist 在 .gitignore 里。
# 没有就建一个空占位；已有的（比如 bun run build 的产物）不动。
if [ "$run_backend" -eq 1 ] && [ ! -e web/dist/index.html ]; then
  mkdir -p web/dist
  : > web/dist/index.html
  echo "已建空占位 web/dist/index.html"
fi

if [ "$run_backend" -eq 1 ]; then
  export GOWORK=off

  if [ "$tests_only" -eq 0 ]; then
    step "根模块：go vet ./..."
    go vet ./...
    step "根模块：go build ./..."
    go build ./...

    step "relaykit：go vet ./..."
    (cd relaykit && go vet ./...)
    step "relaykit：go build ./..."
    (cd relaykit && go build ./...)
  fi

  if [ "$run_tests" -eq 1 ]; then
    step "根模块：全量 Go 单元测试（go test -json 包集校验）"
    root_go_test_packages_raw=$(bash scripts/adty/go-test-packages.sh)
    if [ -z "${root_go_test_packages_raw//[[:space:]]/}" ]; then
      echo "check.sh: go-test-packages.sh 返回空包列表" >&2
      exit 1
    fi
    mapfile -t root_go_test_packages <<< "$root_go_test_packages_raw"
    bash scripts/adty/run-go-tests.sh --timeout=20m -- "${root_go_test_packages[@]}"
    step "relaykit：Go 单元测试（go test -json 包集校验）"
    (cd relaykit && bash ../scripts/adty/run-go-tests.sh --timeout=10m -- ./...)
    step "运维、门禁脚本与客服页单元测试"
    node --test scripts/adty/adty_scripts_test.mjs
    node --test scripts/adty/chat_frame_test.mjs
    python3 -m unittest discover -s deploy/adty -p 'test_*.py' -v
  fi
fi

if [ "$run_frontend" -eq 1 ]; then
  step "web：bun install --frozen-lockfile"
  (cd web && bun install --frozen-lockfile)

  if [ "$tests_only" -eq 0 ]; then
    step "plugins：lint 和格式检查"
    make check-plugins
    step "web：bun run lint"
    (cd web && bun run lint)
    step "web：bun run format:check（只读临时目录校验）"
    (cd web && bun run format:check)
    step "web：bun run copyright:check"
    (cd web && bun run copyright:check)
    step "web：bun run typecheck"
    (cd web && bun run typecheck)
    step "web：bun run knip"
    (cd web && bun run knip)
    step "web：bun run build"
    (cd web && bun run build)
    step "web：正式语言键完整性检查（scripts/adty/i18n-check.mjs）"
    (cd web && node scripts/adty/i18n-check.mjs)
  fi

  if [ "$run_tests" -eq 1 ]; then
    step "web：全量 Vitest 单元测试"
    (cd web && bun --bun vitest run)
  fi
fi

if [ "$run_docs" -eq 1 ]; then
  step "docs-site：安装依赖并构建"
  (cd docs-site && bun install --frozen-lockfile && VITEPRESS_BASE=/docs/ VITEPRESS_OUT=../dist bun run build)
  if [ ! -e web/dist/index.html ]; then
    mkdir -p web/dist
    : > web/dist/index.html
  fi
  step "docs：同域白标文档零泄露回归检查"
  GOWORK=off ADTY_REQUIRE_DOCS_DIST=1 go test -json -count=1 ./router -run '^TestAdtyDocsBuiltDistZeroWhiteLabelLeak$' | python3 scripts/adty/filter-gotest-json.py --mode docs
  step "docs：文档与代码引用严格检查（doc-refs.mjs --strict）"
  node scripts/adty/doc-refs.mjs --strict
fi

step "检查全部通过"
