#!/usr/bin/env bash
# Collect a read-only evidence bundle from the live VM. Prints to stdout.
# Nothing is written on the remote; no restart, no redis/rclone mutation.
#
# Usage: collect.sh [user@host] [unit]
# Env:   KEY (ssh identity, default ~/.ssh/espx_vultr)
set -euo pipefail

HOST="${1:-${SIMLIVE_VM_HOST:-}}"
UNIT="${2:-simlive-engines.service}"
KEY="${KEY:-${SIMLIVE_VM_KEY:-$HOME/.ssh/espx_vultr}}"

if [ -z "$HOST" ]; then
  echo "no host given: pass user@host or set SIMLIVE_VM_HOST" >&2
  exit 2
fi

ssh -o BatchMode=yes -o ConnectTimeout=15 -i "$KEY" "$HOST" "UNIT='$UNIT' bash -s" <<'REMOTE'
set -u
echo "===== units ====="
systemctl list-units 'simlive*' --no-legend 2>/dev/null || true

echo; echo "===== unit: $UNIT ====="
systemctl show "$UNIT" -p WorkingDirectory -p EnvironmentFiles -p NRestarts \
  -p ActiveEnterTimestamp -p ExecStart 2>/dev/null || true

echo; echo "===== effective env (app-loaded .env wins over unit Environment=) ====="
PID=$(pgrep -f 'bin/engines|bin/planner|bin/api' | head -1 || true)
if [ -n "${PID:-}" ]; then
  tr '\0' '\n' < "/proc/$PID/environ" \
    | grep -E '^(TMP_DIR|REDIS_ADDR|DB_HOST|DB_NAME|ENABLE_CLEAN_UP|SIMLIVE_[A-Z_]+|RETENTION_SECONDS)=' || true
else
  echo "no simlive process found"
fi

echo; echo "===== processes ====="
pgrep -af 'bin/(engines|planner|api)' || true

echo; echo "===== capacity ====="
df -h / 2>/dev/null | tail -2
df -i / 2>/dev/null | tail -2

echo; echo "===== containers ====="
docker ps --format '{{.Names}}\t{{.Image}}\t{{.Ports}}' 2>/dev/null || true

echo; echo "===== error histogram (last 30m, paths/seq normalised) ====="
journalctl -u "$UNIT" --since '30 min ago' --no-pager 2>/dev/null \
  | grep -E '"level":"(ERROR|WARN)"' \
  | python3 -c '
import sys, json, re
from collections import Counter
counts, noise = Counter(), 0
for line in sys.stdin:
    i = line.find("{")
    if i < 0:
        continue
    try:
        d = json.loads(line[i:])
    except Exception:
        continue
    msg = d.get("msg", "")
    if "same segment is already being processed" in msg:
        noise += 1
        continue
    msg = re.sub(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}", "<UUID>", msg)
    msg = re.sub(r"seg_\d+\.ts", "seg_N.ts", msg)
    msg = re.sub(r"\b\d+\b", "N", msg)
    counts[(d.get("level", "?"), msg)] += 1
for (lvl, msg), n in counts.most_common(20):
    print("%6d %-5s %s" % (n, lvl, msg[:160]))
print("(suppressed %d x same-segment-dedupe warnings)" % noise)
' || true

echo; echo "===== deletion / reconcile events (last 2h) ====="
journalctl -u "$UNIT" --since '2 hours ago' --no-pager 2>/dev/null \
  | grep -E 'Pruning orphaned|no longer active|definition changed|ActiveChannels error|cleanup disk error' || echo 'none'

echo; echo "===== rclone errors (last 6h) ====="
journalctl -u "$UNIT" --since '6 hours ago' --no-pager 2>/dev/null \
  | grep -E 'rclone copyto (error|timed out|cancelled)' | tail -10 || echo 'none'

echo; echo "===== redis keyspace ====="
docker exec simlive_redis redis-cli INFO keyspace 2>/dev/null | grep -E '^db' || true
docker exec simlive_redis redis-cli DBSIZE 2>/dev/null || true

echo; echo "===== rclone remotes ====="
rclone listremotes 2>/dev/null || true
REMOTE
