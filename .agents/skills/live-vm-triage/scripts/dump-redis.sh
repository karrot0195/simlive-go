#!/usr/bin/env bash
# Dump a remote Redis/Valkey into a local TSV. Read-only on the remote:
# SCAN + DUMP per key, so no BGSAVE/fork and no writes.
#
# Usage: dump-redis.sh <out-file> [user@host]
# Env:   KEY (ssh identity, default ~/.ssh/espx_vultr)
#        CONTAINER (default simlive_redis)
#
# TSV: type <TAB> pttl <TAB> key <TAB> base64(dump payload)
# `redis-cli --raw` appends a newline to binary replies, so one byte is stripped
# before base64 — otherwise RESTORE rejects the payload checksum.
set -euo pipefail

OUT="${1:?usage: dump-redis.sh <out-file> [user@host]}"
HOST="${2:-${SIMLIVE_VM_HOST:-}}"
KEY="${KEY:-${SIMLIVE_VM_KEY:-$HOME/.ssh/espx_vultr}}"
CONTAINER="${CONTAINER:-simlive_redis}"

if [ -z "$HOST" ]; then
  echo "no host given: pass user@host or set SIMLIVE_VM_HOST" >&2
  exit 2
fi

mkdir -p "$(dirname "$OUT")"

ssh -o BatchMode=yes -o ConnectTimeout=15 -i "$KEY" "$HOST" "
R='docker exec $CONTAINER redis-cli --raw'
docker exec $CONTAINER redis-cli --scan --pattern '*' | sort | while IFS= read -r k; do
  t=\$(\$R TYPE \"\$k\")
  p=\$(\$R PTTL \"\$k\")
  d=\$(\$R DUMP \"\$k\" | head -c -1 | base64 -w0)
  printf '%s\t%s\t%s\t%s\n' \"\$t\" \"\$p\" \"\$k\" \"\$d\"
done
" > "$OUT"

echo "wrote $(wc -l < "$OUT") keys to $OUT ($(du -h "$OUT" | cut -f1))"
