# timeline-duration-check — Experience

## 2026-12-01: gap investigation (planner old-format skip)

- The timeline zset (`simlive:timeline:<session-id>`) also answers **gap** questions, not just duration questions: sort by `running_time`, flag `next.running_time - (prev.running_time + prev.duration) > 10`. UI: `client/src/views/RunningChannelsTimeline.vue` (`gapSeconds`, `channelSummary`).
- Gap signature: hole starts right after the previous asset's last segment and the next entry is a **different asset at `vod_000.ts` with a whole-second running_time** → a whole programme was skipped, and the next one anchored at its EPG start (`anchorTimelineStart`).
- Correlate holes with `tmp/simlive-go/epg-cache/<channel-id>.json` (retained provider schedule; fields use Go JSON tags: `schema_ver`, `programmeStreams`, `is_vod`). Compare per-programme: schedule contiguous but timeline missing = planner skipped it.
- Old-format tell (2026-12): asset present only as legacy layout (`vod.m3u8` master + `L_0/vod_XXX.ts`, no `playout.m3u8`, no `/v2/` in `stream_id`), while `partner_client.go` hardcoded `SchemaVersion: 3`. `rclone cat` returns **exit 0 + empty body** for missing objects → zero specs → old silent `return nil` skip. Grep `logs/planner.log` for `[OLD-FORMAT]` to list assets to re-prepare.
- Useful one-liners: `rclone lsl "partner-video-lib:partner-video-lib/<id>/"` to inspect an asset's layout; `rclone cat .../playout.m3u8 | head` to check schema-3 manifest.
- Planner process: `bin/planner` via `make start-planner`; ticks every ~60s, short-circuits on `HasDateInTimeline`.
