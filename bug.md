# Bug: partial VOD uploads leave LIVE channels requesting `.ts` objects that do not exist

**Status:** open, recurring · **Severity:** critical (LIVE channels publish playlists pointing at missing segments) · **First seen:** 2026-12-11 17:00:24 +07 · **Updated:** 2026-12-11 18:10 +07

## Summary

Playout engines fail segment downloads with:

```
[ENGINE:<channel>]: download error tmp/simlive-go/<channel>/360p/seg_53835.ts
  - verify dest after download: stat ...: no such file or directory
```

The engine is not failing to fetch. The objects it asks for **do not exist in storage**: the
asset's manifest is complete, but one or more renditions were only partially uploaded
(`vod.m3u8` declares N segments, the bucket holds fewer). The planner is correct — it emits
`{rendition}/vod_N.ts` for indices that are valid within the manifest.

This is not a single bad asset. Sampled assets show different cut-off points per rendition, so
the failure **moves between channels** as the schedule advances past each truncated programme.

## Impact

- A channel whose current programme is truncated fails every 500 ms tick for the affected
  rendition(s), while `status=LIVE`.
- The published playlist can reference a segment that is not on disk → viewer 404s. Observed on
  `3db065d1` at 17:22: the playlist contained only `seg_53158.ts`, which was absent from all rungs.
- The download worker pool (`MAX_WORKERS=20` from `.env`, which overrides the unit's 50) churns
  retries for dead segments for the duration of the programme.
- Measured error volume, channel `3db065d1` only: **18,193** `verify dest` errors since 00:00
  (measured 17:35). Last 30 min at 17:37: **7,005 (360p) / 4,521 (720p) / 4,520 (1080p)**.
- Recurs elsewhere: `0739c0f0` (Cartoon Classics New playout) produced **1,679** errors in
  10 min from 17:55, 360p only.

## Environment

| Item | Value |
|---|---|
| Host | `140.82.51.24` (`simlive5`) |
| Units | `simlive-engines` (pid 1332588), `simlive-planner`, `simlive-api` |
| Service uptime | since 2026-12-09 06:41 +07, `NRestarts=0` |
| rclone | v1.69.3 |
| Redis | container `simlive_redis` (`redis:7-alpine`, 7.4.11) at `127.0.0.1:6371` |
| Postgres | container `simlive_postgres` (`postgres:15-alpine`) at `127.0.0.1:5432` |
| Effective `TMP_DIR` | `./tmp/simlive-go` — from app-loaded `.env`, **not** the unit's `outputs` |
| `MAX_WORKERS` | 20 (`.env`), unit declares 50 |
| Disk | `/` 61G, 40% used; inodes 2% — not a capacity problem |
| Journal retention | only ~last 30 min retained (earliest entry 17:37:14) |

## Root cause

**Incomplete uploads: manifest complete, objects short, per rendition.** Object counts verified
with `rclone lsf`/`lsjson` (`vod_N.ts` files per rung vs `EXTINF` count in that rung's `vod.m3u8`):

| Asset (`espx-video-lib:espx-video-lib/v2/<id>`) | Declared | `L_0` 360p | `L_1` 720p | `L_2` 1080p |
|---|---|---|---|---|
| `tZNvUqc4Z0YhKrtjlkojVhV9` | 788 | 351 | 415 | 415 |
| `FdE8SHdhLGLVdjgyznrwn04t` | 860 | 548 | **860** | 724 |
| `I92c0tFuhLr0cNuQZ8WfpEVA` | 944 | 451 | 165 | 935 |
| `1SKQvSXo8d7FPhK3AssKrD3t` | 319 | 179 | 319 | — |
| `nYG0h0wLECsECtwBow95YkHo` | 136 | 136 | 136 | 136 (healthy) |

Prevalence: across **28 sampled assets**, 5 had at least one short rung (~15%). The cut-off is
independent per rendition, which points at the upload step aborting partway through a rung rather
than at a bad manifest or a planner bug.

Upload timing for `tZNvUqc4…`: last object `L_0/vod_350.ts` at 14:30:23, `L_1/vod_414.ts` at
14:31:54, manifest `vod.m3u8` at **14:41:11** — all 2026-11-14. The upload stopped and the manifest
was written afterwards, so the bucket advertises more than it holds.

The manifests themselves are valid: 788 `EXTINF`, continuous `EXT-X-PTS-RANGE`, `#EXT-X-ENDLIST`,
and `vod_538.ts` / `vod_787.ts` are listed.

## Why it is reported as a "download error"

`internal/storage/rclone.go:54` treats only a non-zero exit as failure:

```go
cmd := exec.CommandContext(ctx, "rclone", "copyto", srcRemotePath, localDestPath)
err := cmd.Run()          // exits 0 for a missing source
```

`rclone copyto` on a non-existent object prints `There was nothing to transfer`, exits **0**, and
creates no destination file. `internal/engine/engine.go:499-510` then falls through to the
post-download `os.Stat` and reports `verify dest after download`, which reads like a local or
network fault.

Verified on the host (read-only):

| Probe | Result |
|---|---|
| `rclone copyto …/L_0/vod_538.ts /tmp/x` (absent) | `exit=0`, "There was nothing to transfer", no file |
| `rclone copyto …/L_0/vod_300.ts /tmp/y` (present) | `exit=0`, 514,368-byte file |
| `rclone lsjson …/L_1/vod_415.ts` | `[]` (absent); `vod_414.ts` → `"Size":949964` |
| `rclone cat` on an absent object | `exit=0`, empty body |

## Investigation summary

1. **Logs** — the only error kind was `verify dest after download`; **zero** `rclone copyto error`,
   `timed out`, or `cancelled` entries in 6 h. Grouping by channel/rung isolated the affected channel.
2. **Deletion rule-out** — no `Pruning orphaned`, `no longer active`, `definition changed`,
   `ActiveChannels error`, or `cleanup disk error` events. Per-channel download cycles are
   serialized by `downloadingChannels`, and `syncLocalCacheDir` only deletes at cycle start, so
   nothing removed a destination file mid-download.
3. **Capacity** — disk 40%, inodes 2%.
4. **Environment** — `/proc/1332588/environ` shows `TMP_DIR=./tmp/simlive-go`, overriding the unit's
   `Environment=TMP_DIR=/root/simlive-go/outputs`. Log paths are relative to `/root/simlive-go`.
   Rung directories existed but held only `playlist.m3u8`.
5. **Data plane** — `simlive:timeline:<ch>` maps `sequence → storage_path`; `playout_channels`
   confirmed channel identity and `status=LIVE`. Timeline entries point at legitimate indices.
6. **Source objects** — `rclone lsf`/`lsjson` established declared vs present per rung, and mtimes
   showed upload-abort → manifest-after.
7. **Scope** — direct object probes plus a 28-asset sample showed the defect is systemic but
   intermittent (~15% of assets), and that it rotates between channels with the schedule.

No changes were made on the VM: reads only, plus two `/tmp` probes that were deleted.

## Timeline on 2026-12-11

| Time (+07) | Event |
|---|---|
| 17:00:24 | first `verify dest` error on `3db065d1` (SportsTVPlus) — 360p first, since its `L_0` is shortest |
| ~17:05 | 720p/1080p join once they pass `vod_414` |
| 17:22:48 | playlist reduced to a single, non-existent `seg_53158.ts` |
| 17:54:41 | last `3db065d1` error — the channel advanced to `iwURMoMSVAU1x09BeLCtMhtn` (complete asset) and recovered; all rungs repopulated with `.ts` + `.pts` |
| 17:55:38 | same failure appears on `0739c0f0` (Cartoon Classics), asset `FdE8SHdhLGLVdjgyznrwn04t`, `vod_619.ts`, 360p |

The "recovery" is schedule-driven, not a fix: any channel re-hits this when it returns to a
truncated programme.

## Reproduction

```sh
B=espx-video-lib:espx-video-lib/v2/tZNvUqc4Z0YhKrtjlkojVhV9
rclone cat $B/L_1/vod.m3u8 | grep -c EXTINF                  # 788
rclone lsf --files-only $B/L_1 | grep -c '\.ts$'             # 415
rclone lsjson $B/L_1/vod_538.ts                              # []
rclone copyto $B/L_1/vod_538.ts /tmp/probe.ts; echo $?; ls /tmp/probe.ts   # 0, missing
```

## Detection (run after every upload, and as a periodic check)

```sh
for a in $(rclone lsf --dirs-only espx-video-lib:espx-video-lib/v2/); do
  a=${a%/}
  for r in L_0 L_1 L_2; do
    d=$(rclone cat espx-video-lib:espx-video-lib/v2/$a/$r/vod.m3u8 2>/dev/null | grep -c EXTINF)
    o=$(rclone lsf --files-only espx-video-lib:espx-video-lib/v2/$a/$r 2>/dev/null | grep -cE '^vod_[0-9]+\.ts$')
    [ "$d" != "$o" ] && echo "$a $r declared=$d objects=$o"
  done
done
```

## Fixes

**Data / uploader (unblocks channels)**

1. Re-upload the missing tails: `tZNvUqc4…` needs `L_0 ≥351` and `L_1/L_2 ≥415`; `FdE8SHdh…`
   needs `L_0 ≥548` and `L_2 ≥724`; `I92c0tFu…` needs `L_0 ≥451` and `L_1 ≥165`.
2. Make the upload atomic per rendition: verify object count == manifest `EXTINF` count before
   writing `vod.m3u8`/`playout.m3u8`, and delete/retry on mismatch.
3. Only as a stop-gap: republish a manifest truncated at the uploaded count — silently shortens the
   programme (`tZNvUqc4…` from ~52 min to ~27.7 min), so prefer (1).

**Code (stops the misleading loop)**

1. Treat a missing/empty source as its own error: pre-check with `rclone size`/`lsjson`, or inspect
   stderr for "nothing to transfer", and surface `source object missing: <src>`.
2. Back off instead of retrying the same dead segment every 500 ms; mark the channel degraded.
3. Do not publish playlist entries whose `.ts` is absent locally.

**Observability**

4. Journald keeps only ~30 min at this error rate, which destroys incident forensics — raise
   retention/cap or ship logs off-host.

## Artifacts

- Redis snapshot + restore scripts: `.personal/redis/` (gitignored) — `simlive-20261211.rdb`,
  `redis-dump-20261211.tsv`
- Investigation playbook: `.agents/skills/live-vm-triage/`
- Run notes: `.specific/exprences/live-vm-triage.md`
