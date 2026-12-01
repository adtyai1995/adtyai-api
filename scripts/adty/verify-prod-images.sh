#!/usr/bin/env bash
# Production deployment image admission preflight (TOOL-11).
# Every production image tag MUST strictly match:
#   ^ghcr\.io/adtyai1995/adtyai-(api|edge):sha-[0-9a-f]{7}$
# Usage:
#   bash scripts/adty/verify-prod-images.sh ghcr.io/adtyai1995/adtyai-api:sha-22c79e2
#   bash scripts/adty/verify-prod-images.sh --env-file deploy/adty/.env
set -euo pipefail

ALLOWED_REGEX='^ghcr\.io/adtyai1995/adtyai-(api|edge):sha-[0-9a-f]{7}$'

usage() {
  echo "Usage: bash scripts/adty/verify-prod-images.sh [--env-file <path>] [image-ref...]" >&2
  exit 2
}

images=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --env-file)
      [ "$#" -ge 2 ] || usage
      env_file="$2"
      shift 2
      if [ ! -f "$env_file" ]; then
        echo "verify-prod-images: env file not found: $env_file" >&2
        exit 1
      fi
      found_in_file=0
      while IFS= read -r raw_line || [ -n "$raw_line" ]; do
        line="${raw_line%$'\r'}"
        case "$line" in
          '' | '#'*) continue ;;
        esac
        key="${line%%=*}"
        val="${line#*=}"
        key="$(printf '%s' "$key" | tr -d '[:space:]')"
        case "$key" in
          ADTY_IMAGE | ADTY_API_IMAGE | API_IMAGE | EDGE_IMAGE | ADTY_EDGE_IMAGE | IMAGE)
            val="${val#\"}"
            val="${val%\"}"
            val="${val#\'}"
            val="${val%\'}"
            images+=("$val")
            found_in_file=1
            ;;
        esac
      done < "$env_file"
      if [ "$found_in_file" -eq 0 ]; then
        echo "verify-prod-images: no image variable found in $env_file" >&2
        exit 1
      fi
      ;;
    -h | --help)
      usage
      ;;
    -*)
      usage
      ;;
    *)
      images+=("$1")
      shift
      ;;
  esac
done

if [ "${#images[@]}" -eq 0 ]; then
  usage
fi

bad=0
for img in "${images[@]}"; do
  if [[ "$img" =~ $ALLOWED_REGEX ]]; then
    echo "PASS: $img"
  else
    echo "FAIL: invalid production image tag (must match $ALLOWED_REGEX): $img" >&2
    bad=1
  fi
done

exit "$bad"
