---
name: timeline-duration-check
description: Check a live session's Redis timeline for HLS .ts segments whose duration is not 4 seconds, and report streams with consecutive non-4s .ts files. Use when the user asks to check Redis for a session/channel ID for ts duration issues, non-4s segments, consecutive off-duration .ts files, or segment duration mismatches in simlive.
argument-hint: "<session-id> [--redis-addr host:port]"
metadata:
  author: simlive
---

# Timeline Duration Check

Verify that every HLS `.ts` segment a live session served is 4 seconds long, and identify which **source stream** supplied the off-duration segments. Works on the timeline zset written by the engine pipeline.

## Inputs

- `<session-id>` (required): the session/channel UUID, e.g. `3db065d1-269e-45d6-95fc-0ad3f0adcf67`
- Redis address: `--redis-addr host:port`, else `$REDIS_ADDR`, else `.env` in repo root, else `localhost:6379` (this project commonly uses `localhost:6371`)

## Quick Start

```sh
python3 .agents/skills/timeline-duration-check/scripts/check_timeline_durations.py <session-id>
# fail the command if any stream has 2+ consecutive non-4s segments (CI-style)
python3 .agents/skills/timeline-duration-check/scripts/check_timeline_durations.py <session-id> --fail-on-findings
```

Run from the repo root. Requires `python3` and `redis-cli` in PATH; no pip packages needed.

## How It Works

1. Reads `simlive:timeline:<session-id>` (a zset scored by start time) with `ZRANGE 0 -1`.
2. Parses each member as JSON; groups entries by **source stream** = `storage_path` up to (not including) `{rendition}`, e.g. `partner-video-lib:partner-video-lib/v2/<asset-id>`.
3. Dedupes duplicate rows (ad-break marker rows appear twice — once with `splice_inserts`, once without — same `sequence`+`storage_path`).
4. Sorts by `running_time`, then `sequence`.
5. Flags segments with `abs(duration - 4.003989) > 0.01` and reports runs of >= `--min-run` (default 2) consecutive non-4s segments per stream, plus a `consecutive_pairs` count.

## Reading the Result

- `[ok]` stream: at most isolated non-4s segments, no consecutive run.
- `[FAIL]` stream: contains a run of >= 2 consecutive non-4s segments. Report the stream's `storage_path`, the run's sequence numbers, filenames and durations.

Typical baseline in this project (healthy session):

- main VOD stream (`v2/<id>`): uniform `4.003989`
- `ads-v4`: uniform `4.003989`, plus isolated `0.959` tail clip `vod_020.ts` (never consecutive)
- any other asset id with wildly varying durations (e.g. dominant `10.427`) was **not cut to 4s segments** and will fail — flag it as an asset-preparation/planner issue, not an engine bug.

## Caveats

- The timeline grows while the session is live; counts change between runs. Snapshot twice if a stable number matters.
- Non-4s != broken by itself (ad tail clips, asset boundaries). The signal is **consecutive** non-4s segments within one stream.
- `zrange` output is huge for long sessions; the script parses it directly, don't paste raw dumps into context — read the script's summary instead.

## Manual Fallback

```sh
redis-cli -h <host> -p <port> --scan --pattern '*<session-id>*'   # list session keys
redis-cli -h <host> -p <port> zcard simlive:timeline:<session-id>
redis-cli -h <host> -p <port> zrange simlive:timeline:<session-id> 0 -1 > /tmp/tl.jsonl
# then group by storage_path prefix and histogram `duration` with jq/python
```
