#!/usr/bin/env bash
# Restore a dump produced by dump-redis.sh into a LOCAL Redis/Valkey instance.
# Never point this at production.
#
# Usage: restore-redis.sh <dump-file> [port]
#
# Requires the server's RDB version to be >= the source. Prod runs Redis 7.4.x
# (payload version 12), which Valkey 9 / Redis 7.2 reject — use redis:7-alpine:
#   podman run -d --rm --name redis-sim -p 6398:6379 docker.io/library/redis:7-alpine
set -euo pipefail

DUMP_FILE="${1:?usage: restore-redis.sh <dump-file> [port]}"
PORT="${2:-6398}"
CLI=(redis-cli -p "$PORT" --no-auth-warning)

"${CLI[@]}" FLUSHALL >/dev/null

n=0
fail=0
while IFS=$'\t' read -r type pttl key payload; do
  if [ -z "${key:-}" ] || [ -z "${payload:-}" ]; then
    continue
  fi
  if [ "$pttl" = "-2" ]; then
    continue
  fi
  if [ "$pttl" -lt 0 ]; then
    pttl=0
  fi
  reply=$(printf '%s' "$payload" | base64 -d | "${CLI[@]}" --raw -x RESTORE "$key" "$pttl" 2>&1 || true)
  if [ "$reply" = "OK" ]; then
    n=$((n + 1))
  else
    fail=$((fail + 1))
    echo "FAILED: $type $key -> $reply" >&2
  fi
done < "$DUMP_FILE"

echo "restored=$n failed=$fail"
echo -n "dbsize="; "${CLI[@]}" DBSIZE
