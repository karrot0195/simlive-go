---
name: live-vm-triage
description: Read-only diagnosis of the live SimLive VM — logs, Redis, object storage, disk, playlist state — with zero production impact. Use when asked to check why a channel fails, investigate "download error" / missing .ts segments, inspect prod engine or planner logs, export prod Redis for local simulation, or confirm whether a fault is transport, programme data, or an engine bug.
argument-hint: "<symptom|channel-id> [--host user@ip] [--key path]"
metadata:
  author: simlive
  source: run 2026-12-11 (download error / truncated asset)
---

# Live VM Triage (read-only)

Investigate the production VM without changing it. Every step below is a read.
The output is a verdict: **transport**, **programme data**, or **code defect** — with evidence.

## Hard rules

- **Never** restart/reload units, deploy, edit files, `redis-cli SET/DEL/FLUSH*`, `rclone copy/move/delete/sync` to prod remotes, or call `PurgeChannel`.
- **Allowed**: `journalctl`, `systemctl show|cat|status`, `ps/pgrep`, `ss`, `df`, `ls/stat/du`, `docker ps|exec` (read-only cmds), `psql SELECT`, `redis-cli TYPE|GET|MGET|TTL|PTTL|ZCARD|ZRANGE|SCAN|INFO|DUMP`, `rclone cat|lsf|lsjson|lsl|size`.
- No `rclone --rdb`, `BGSAVE`, or `SAVE` (each forks/saves on prod).
- If a probe must write (e.g. one `rclone copyto` into `/tmp`), keep it single, delete it, and say so in the report.
- Never print secrets from `/root/simlive-go/.env` — show key names only.

## 0. Resolve the target

Order: `--host`/`--key` → `$SIMLIVE_VM_HOST`/`$SIMLIVE_VM_KEY` → `.personal/deploy-targets.json` → ask.
Always use `-o BatchMode=yes -o ConnectTimeout=15`.

## 1. Frame the symptom

```sh
ssh -i "$KEY" "$HOST" "systemctl list-units 'simlive*' --no-legend"
ssh -i "$KEY" "$HOST" "systemctl cat simlive-engines.service | sed -n '1,60p'"
ssh -i "$KEY" "$HOST" "systemctl show simlive-engines.service -p WorkingDirectory -p NRestarts -p ActiveEnterTimestamp"
ssh -i "$KEY" "$HOST" "journalctl -u simlive-engines.service -n 200 --no-pager | grep -B5 '<symptom>'"
```

Then reduce noise before reading further:

```sh
journalctl -u simlive-engines.service --since '1 hour ago' --no-pager \
  | grep -vE 'same segment is already being processed'
```

Classify scope with counts, not impressions — strip paths/sequence numbers and group:

```sh
journalctl -u simlive-engines.service --since '30 min ago' --no-pager \
  | grep '<pattern>' | sed -E 's/seg_[0-9]+\.ts/seg_N.ts/g' | sort | uniq -c | sort -rn | head
```

## 2. Read the effective environment (not the unit file)

The app loads `.env`, which **overrides** systemd `Environment=` — the unit's `TMP_DIR`
may not be the live one.

```sh
PID=$(ssh ... "pgrep -f 'bin/engines' | head -1")
ssh ... "tr '\0' '\n' < /proc/$PID/environ | grep -E '^(TMP_DIR|REDIS_ADDR|DB_)'"
```

If `TMP_DIR` is relative (seen: `./tmp/simlive-go`), every path in the logs is relative to
`WorkingDirectory`. Resolve before `ls`/`stat`.

## 3. Rule out deletion before blaming transport

Find anything that wipes channel dirs:

```sh
journalctl -u simlive-engines.service --since '2 hours ago' --no-pager \
  | grep -E 'Pruning orphaned|no longer active|definition changed|ActiveChannels error|cleanup disk error'
```

- Empty → no purge/reconcile happened; engine `syncLocalCacheDir` only deletes at cycle start,
  and per-channel download cycles are serialized by `downloadingChannels`.
- Also check capacity: `df -h /` and `df -i /`.

## 4. Read the data plane

Prod data services are containers behind docker-proxy; the host has **no** `redis-cli`/`psql`.

```sh
docker ps --format '{{.Names}}\t{{.Image}}\t{{.Ports}}'   # simlive_redis 127.0.0.1:6371, simlive_postgres :5432
docker exec simlive_redis redis-cli --scan --pattern '*'
docker exec simlive_postgres psql -U postgres -d simlive -c '\dt'
```

Key map:

| Key | Contents |
|---|---|
| `simlive:timeline:<ch>` | zset, JSON per member: `sequence`, `storage_path`, `duration`, `pts_*`, `splice_inserts` |
| `simlive:hls:<ch>` / `:rendition:<r>` | published master / per-rung playlist |
| `planner:cursor:<ch>` | planner position |
| `simlive:renditions:<ch>` | active ladder metadata |

Only two tables exist: `playout_channels`, `monitored_channels`. A channel is live when
`status='LIVE'` and `is_active=t`.

## 5. Check the source objects

```sh
rclone listremotes
rclone lsjson '<remote:path/object>'     # [] and exit 0 == object ABSENT
rclone lsf --files-only '<remote:path>/' | tail
rclone cat '<remote:path/manifest.m3u8' | grep -c EXTINF
```

For a segment download failure, decide in this order:

1. `grep -c 'rclone copyto (error|timed out|cancelled)'` is **0** and the log says
   `verify dest after download: stat ... no such file` →
   rclone returned success and wrote nothing. **Suspect a missing source object.** Not network.
2. Compare declared vs present: `vod.m3u8` EXTINF count vs count of `vod_*.ts` objects per rung.
   Probe the boundary directly (`vod_414`, `vod_415`) with `rclone lsjson`.
3. Declared > present → **programme/upload data**: the manifest is fine, the objects were never
   uploaded. Confirm with mtimes: last segment time < manifest time means the upload stopped and
   the manifest landed afterwards.
4. Declared == present but dest still missing → engine-local: wrong/relative `TMP_DIR`, perms,
   or a genuine deletion race. Re-check step 2 and step 3.
5. Errors on **every** channel → VM-wide (disk, rclone config, credentials), not one asset.

Then map it back to the programme: channel row → asset → `storage_path` prefix →
`planner:cursor:<ch>` and timeline sequences. Report the asset ID and per-rung gaps.

**Always scope the defect before concluding "one bad asset."** Check several assets and all
three rungs — cut-offs differ per rendition (seen: 860 declared / 548 / 860 / 724):

```sh
for a in $(rclone lsf --dirs-only <remote>:<prefix>/ ); do
  a=${a%/}
  for r in L_0 L_1 L_2; do
    d=$(rclone cat <remote>:<prefix>/$a/$r/vod.m3u8 2>/dev/null | grep -c EXTINF)
    o=$(rclone lsf --files-only <remote>:<prefix>/$a/$r 2>/dev/null | grep -cE '^vod_[0-9]+\.ts$')
    [ "$d" != "$o" ] && echo "$a $r declared=$d objects=$o"
  done
done
```

A channel that stops erroring has usually just advanced to a complete asset — re-check it when the
schedule loops back. Note the measurement time with any count: a noisy service can roll the journal
out from under you within half an hour.

## 6. Snapshot Redis for local simulation

```sh
.agents/skills/live-vm-triage/scripts/dump-redis.sh .personal/redis/redis-dump-$(date +%Y%m%d).tsv "$HOST"
.agents/skills/live-vm-triage/scripts/restore-redis.sh .personal/redis/redis-dump-20261211.tsv 6398
```

Keep snapshots in `.personal/` (gitignored). Start the matching server with
`podman run -d --rm --name redis-sim -p 6398:6379 docker.io/library/redis:7-alpine`,
and stop it when done.

## 7. Report

Verdict first, then evidence: channel name/ID, asset path, declared vs actual segment counts,
first/last error timestamps, and the code lines that misclassify the error. Any remediation is a
**change** — label it as such and get approval; do not perform it.

## Known traps

| Trap | Reality |
|---|---|
| `rclone copyto` of a missing object | exits **0**, "There was nothing to transfer", writes nothing |
| `rclone cat` of a missing object | exits **0** with an empty body |
| `redis-cli --raw DUMP` | appends `\n` → strip with `head -c -1` before base64 or `RESTORE` fails "version or checksum wrong" |
| `redis-cli` exit code | stays **0** on `-ERR` replies — verify the reply text / `DBSIZE` |
| RDB payload v12 (Redis 7.4.x) | rejected by Valkey 9 / Redis 7.2 — restore into `redis:7-alpine` (7.4.x), same as prod |
| `.env` vs systemd | app-loaded `.env` wins; unit `Environment=` may be stale |
| `simlive:timeline` zset | sliding window — counts drift after a snapshot; compare TTLs instead |
| `same segment is already being processed` | per-tick dedupe noise, not an error |
| `verify dest after download` | engine's fallback when rclone exits 0 without producing the file |
