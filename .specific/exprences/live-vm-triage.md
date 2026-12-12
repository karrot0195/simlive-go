# live-vm-triage — Experience

## 2026-12-11: "download error" on 3db065d1 (truncated asset)

- Symptom `[ENGINE:<ch>]: download error <dest> - verify dest after download: stat ...: no such file` is **not** a transport fault. `CopyTo` returned nil, so `rclone copyto` exited 0 and wrote nothing — the source object was missing (`internal/storage/rclone.go` only errors on non-zero exit).
- Proof without touching prod: `rclone copyto --dry-run -vv <missing> /tmp/x` → `There was nothing to transfer`, exit 0; a known-good object copies normally (514 KB). `rclone cat` on a missing object also exits 0 with an empty body (same trap as the old-format planner skip).
- Root cause was **programme data**: asset `espx-video-lib:espx-video-lib/v2/tZNvUqc4Z0YhKrtjlkojVhV9` declares 788 segments in `vod.m3u8`/`playout.m3u8`, but the bucket holds only 415 (`vod_414` last) on `L_1`/`L_2` and 351 (`vod_350`) on `L_0`. Last segment mtime 14:31:54, manifest mtime 14:41:11 → upload stopped, manifest landed after.
- Fast discriminator: `rclone cat <asset>/<rung>/vod.m3u8 | grep -c EXTINF` vs `rclone lsf --files-only <asset>/<rung> | grep -c '\.ts$'`. Equal counts in other sampled assets (194/194, 694/694) proved the pipeline is healthy and this asset is the outlier.
- Error onset maps to the rung crossing its last object (360p first, since `L_0` is shorter). Useful framing: `verify dest` = missing source, `rclone copyto error` = real transport.
- Effective `TMP_DIR` came from app-loaded `.env` (`./tmp/simlive-go`), not the unit's `Environment=TMP_DIR=/root/simlive-go/outputs`. Read `/proc/<engine>/environ`; log paths are relative to `WorkingDirectory`.
- Prod Redis/Postgres are docker containers (host has no `redis-cli`/`psql`): `docker exec simlive_redis ...`, `docker exec simlive_postgres psql -U postgres -d simlive`.
- Redis export traps: `redis-cli --raw` appends `\n` to `DUMP` (strip one byte before base64, else `RESTORE` → "version or checksum wrong"); `redis-cli` exits 0 on `-ERR`, so check replies; prod RDB v12 (Redis 7.4.11) will not restore into Valkey 9 / Redis 7.2 — use `redis:7-alpine` (same 7.4.11).
- 24 keys total (14.7 MB) — `simlive:timeline:*` zsets dominate. Timeline is a sliding window, so `ZCARD` drifts after a snapshot; TTLs (86400) aligning within seconds is the integrity check.
- Impact pattern worth reporting: ~20 errors/s, 50-worker pool saturated, and the playlist still advertised `seg_53158.ts`, which is not on disk.
- Engine-side defect to raise separately: treat empty/missing source as a distinct error, stop retrying, and do not publish segments without a local file.

## 2026-12-11 (later): it is systemic, not one asset

- Do **not** stop at the first short asset. Sampling 28 assets in `v2/` found **5 with a short rung (~15%)**, and the cut-off differs per rendition: `FdE8SHdh…` 860 declared / 548 L_0 / **860 L_1** / 724 L_2; `I92c0tFu…` 944 / 451 / 165 / 935. Different rungs, same symptom → the upload aborts partway through a rendition, not a planner or manifest bug.
- Consequently the failure **rotates with the schedule**: `3db065d1` went quiet at 17:54 when it advanced to a complete asset, and `0739c0f0` started failing at 17:55 on `FdE8SHdh…`. A "recovered" channel is not fixed; re-check when the schedule loops back.
- Cheap prevalence command (per asset/rung): `EXTINF` count in `vod.m3u8` vs `rclone lsf --files-only .../<rung> | grep -cE '^vod_[0-9]+\.ts$'`. Run it over the whole `v2/` prefix; a single asset check under-reports badly.
- Env drift is real: `MAX_WORKERS=20` in `.env` vs 50 in the unit, `SIMLIVE_KEEP_BEHIND=10` / `SIMLIVE_DOWNLOAD_AHEAD=50` vs 5/5. Always read `/proc/<pid>/environ`, never the unit file.
- Journald retained only ~30 min at ~20 errors/s — long-window counts measured earlier are not reproducible later. Record the measurement timestamp with every count, and treat log retention as its own operational defect.
- Interpret "downloaded" log lines carefully: the same line is emitted for the early-return skip (marker present), so a high download-success count alongside a missing-file directory is expected, not a contradiction.
