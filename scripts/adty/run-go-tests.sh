#!/usr/bin/env bash
# Verified Go test runner for root and sub-modules:
# 1. Blocks silent-skip GOFLAGS (-run / -skip / -short).
# 2. Resolves the exact expected package set via `go list`.
# 3. Streams `go test -json -count=1` and asserts every expected package emitted a pass event.
set -euo pipefail

if [ "$#" -lt 1 ]; then
  echo "Usage: bash scripts/adty/run-go-tests.sh [--timeout=<dur>] [--extra-flag=<flag>]... -- <pkg-patterns...>" >&2
  exit 2
fi

check_goflags() {
  local raw="${GOFLAGS:-}"
  if [ -z "$raw" ]; then
    return 0
  fi
  if printf '%s\n' "$raw" | grep -Eq '(^|[[:space:]])(--?run(=|[[:space:]]|$)|--?skip(=|[[:space:]]|$)|--?short([[:space:]]|$))'; then
    echo "run-go-tests: refusing GOFLAGS with test-filtering flags (-run/-skip/-short): $raw" >&2
    exit 1
  fi
}

check_goflags

timeout_arg="20m"
extra_flags=()
pkg_patterns=()
parsing_opts=1
while [ "$#" -gt 0 ]; do
  if [ "$parsing_opts" -eq 1 ]; then
    case "$1" in
      --timeout=*)
        timeout_arg="${1#--timeout=}"
        shift
        continue
        ;;
      --extra-flag=*)
        extra_flags+=("${1#--extra-flag=}")
        shift
        continue
        ;;
      --)
        parsing_opts=0
        shift
        continue
        ;;
    esac
  fi
  pkg_patterns+=("$1")
  shift
done

if [ "${#pkg_patterns[@]}" -eq 0 ]; then
  echo "run-go-tests: no package patterns provided" >&2
  exit 2
fi

export GOWORK=off

expected_pkgs="$(go list -f '{{.ImportPath}} {{if or .TestGoFiles .XTestGoFiles}}has_tests{{else}}no_tests{{end}}' "${pkg_patterns[@]}")"
if [ -z "${expected_pkgs//[[:space:]]/}" ]; then
  echo "run-go-tests: go list returned empty package set" >&2
  exit 1
fi

py_verifier="$(cat <<'PY'
from collections import defaultdict, deque
import json
import sys

expected = {}
for line in sys.argv[1].splitlines():
    parts = line.strip().split()
    if len(parts) == 2:
        expected[parts[0]] = parts[1] == "has_tests"

pkg_passed = set()
pkg_failed = set()
pkg_skipped = set()
package_tail = defaultdict(lambda: deque(maxlen=80))
test_tail = defaultdict(lambda: deque(maxlen=80))

for raw in sys.stdin:
    line = raw.strip()
    if not line.startswith("{"):
        continue
    try:
        ev = json.loads(line)
    except Exception:
        continue
    pkg = ev.get("Package") or ""
    test = ev.get("Test") or ""
    action = ev.get("Action") or ""
    out = ev.get("Output") or ""
    if out and pkg:
        package_tail[pkg].append(out)
        if test:
            test_tail[pkg, test].append(out)
    if test and action in ("pass", "skip", "fail"):
        output = test_tail.pop((pkg, test), ())
        if action == "fail":
            sys.stderr.write(f"=== FAIL {pkg}/{test} ===\n")
            sys.stderr.writelines(output)
    if not test and pkg:
        if action == "pass":
            pkg_passed.add(pkg)
        elif action == "fail":
            pkg_failed.add(pkg)
        elif action == "skip":
            pkg_skipped.add(pkg)

failed = sorted(pkg_failed)
if failed:
    for pkg in failed:
        sys.stderr.write(f"=== FAIL {pkg} ===\n")
        sys.stderr.writelines(package_tail[pkg])
    sys.exit(1)

missing = []
for pkg, has_tests in sorted(expected.items()):
    if has_tests:
        if pkg not in pkg_passed:
            state = "skipped" if pkg in pkg_skipped else "no-pass-event"
            missing.append(f"{pkg} ({state})")
    else:
        if pkg not in pkg_passed and pkg not in pkg_skipped:
            missing.append(f"{pkg} (missing-no-test-pkg)")

if missing:
    sys.stderr.write(f"run-go-tests: missing pass events for {len(missing)} expected package(s):\n")
    for item in missing:
        sys.stderr.write(f"  - {item}\n")
    sys.exit(1)

tested_count = sum(1 for v in expected.values() if v)
print(f"PASS: verified {tested_count}/{tested_count} tested Go packages ({len(expected)} total) via go test -json")
PY
)"

set +e
go test -json -count=1 -timeout="$timeout_arg" "${extra_flags[@]}" "${pkg_patterns[@]}" | python3 -c "$py_verifier" "$expected_pkgs"
pipe_status=("${PIPESTATUS[@]}")
rc="${pipe_status[0]}"
py_rc="${pipe_status[1]}"
set -e

if [ "$rc" -ne 0 ] || [ "$py_rc" -ne 0 ]; then
  exit 1
fi
