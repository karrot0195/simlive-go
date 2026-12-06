---
name: channel-future-verify
description: "Verify a channel can be planned into the future from REAL data (upstream XML EPG + Redis timeline) and pinpoint which planner stage broke: EPG fetch, zero-stream programmes, live-edge anchoring (stale-tail/epoch bug), or missing/short Redis coverage. Use when a channel prepares but Redis timeline is empty, segments_emitted is 0, the planner logs no_playable_segments, or the user asks to test/verify a channel against real data."
argument-hint: "--channel <channel-id> [--date YYYY-MM-DD] [--strict] [--json]"
metadata:
  author: simlive
  source: internal/planner/segment_processor.go
---

# Channel Future Verify (real data)

Answers one question with real data, read-only: **for channel X right now, will
the planner produce timeline coverage from the live edge forward — and if not,
which stage broke?**

It is the fastest way to test the "channel prepares but Redis timeline is
empty / `segments_emitted:0`" class of bug without waiting on a full planner
tick.

## When to use

- A channel is `PREPARE`/`LIVE` but `redis-cli zcard simlive:timeline:<id>` is `0`.
- Planner logs `planning produced no playable segments` / `no_playable_segments`.
- You changed anchor/timeline logic in `internal/planner` and want real-EPG proof.
- User asks to "test/verify a channel on future" or "check if it will stream".

## When NOT to use

- Segment duration / consecutive-`.ts` checks → `timeline-duration-check`.
- PMT / SCTE-35 / audio-language checks → `verify-simlive-go`.
- You only want to confirm the planner process is alive — just `ps`/`tail logs`.

## Quick start

```sh
# Human summary (exit 0 = PASS, 1 = FAIL)
python3 .agents/skills/channel-future-verify/scripts/verify_channel_future.py \
  --channel 84dd40fe-689e-4b68-9190-0e67c49d138a

# CI / jq-friendly
python3 .agents/skills/channel-future-verify/scripts/verify_channel_future.py \
  --channel <id> --json

# Fail on transient warnings too (timeline not yet at horizon)
python3 .../verify_channel_future.py --channel <id> --strict
```

Run from the repo root. Needs `python3` (stdlib) and `redis-cli`. No pip.

## Inputs / resolution order

| Input | Flag | Fallback |
|---|---|---|
| Channel id | `--channel` (required) | — |
| EPG date | `--date YYYY-MM-DD` | local today |
| Partner base URL | `--epg-url` | `$EPG_API_URL` → `partner.yaml` `base_url` → `https://api2.espx.cloud` |
| Redis address | `--redis-addr` | `$REDIS_ADDR` → `.env` → `localhost:6379` |
| WindowBufferSeconds | `--buffer` (default 120) | `utils.GetPlannerSettings().WindowBufferSeconds` |
| Horizon | `--horizon` (`end-of-day` or `HH:MM`) | end of local day |

The EPG URL matches the planner: `GET {base}/common/channel/epg/{channel}?%24include_metadata=true&date=…&tz=…`
(see `internal/api/partner_client.go` `GetEPGScheduleItemsFromXML`). The timeline
key is `simlive:timeline:<channel>` (see `timelineKeyFor`).

## What it checks (in order)

1. **EPG fetch** — programmes returned for the date; count, `tz`, base URL.
2. **EPG shape** — programmes covering `now`, future programmes, and any
   programme with **no `<stream>`** (that sets `prevItemIncomplete`).
3. **Anchor simulation** — replays the planner's rules from a *fresh* plan
   (empty tail, the regression case) and reports where the clock starts:
   `live edge`, `EPG grid`, `keep-tail`, or `re-anchor:stale-tail`.
4. **Buggy comparison** — re-runs with the pre-fix `anchorForItem` (returns the
   raw tail with no live-edge floor). If it anchors near the epoch, the
   stale-tail/epoch bug is reproduced on this schedule.
5. **Redis timeline** — actual emitted coverage: count, first segment, last
   end, gaps > 10s, whether it covers now and reaches the horizon.

## Reading the result

- `VERDICT: PASS` — EPG has future coverage, anchor is at/after the live edge,
  and the timeline covers now with no gaps. `~` lines are warnings.
- `VERDICT: FAIL` — see the `-` list. Common ones:
  - `timeline zset is EMPTY` → planner emitted nothing (see cause table below).
  - `first schedulable item anchors BEHIND the live edge` → stale-tail/epoch
    regression in `anchorForItem`.
  - `EPG returned zero programmes` → provider/date/tz problem, not planner.
- `buggy: pre-fix anchor -> 07:00:00 … (EMPTY (bug reproduced))` → the old
  logic would place the clock at the epoch (`0` Unix renders as local `07:00`
  in `Asia/Saigon`/`+07`), so every segment is filtered and Redis stays empty.

## Cause map (empty timeline)

| Signal in this tool | Root cause | Where to fix |
|---|---|---|
| anchor reason `re-anchor:stale-tail`, buggy anchor ≈ epoch | `anchorForItem` kept a stale/zero tail when `prevItemIncomplete` | `internal/planner/segment_processor.go` `anchorForItem` |
| `no-stream past programme` present **and** first active item is past | a zero-stream programme set `prevItemIncomplete` while clock was `0` | same anchor, plus provider stream data |
| `EPG returned zero programmes` | wrong date/tz or upstream empty | provider/`partner.yaml`, not planner |
| timeline has gaps | item skipped mid-day (old-format/asset exhausted) | check `[OLD-FORMAT]` in `logs/planner.log` |
| timeline short of horizon | plan still running, or auto-fill stalled | re-run after a tick; check `auto-fill stalled` log |

## The stale-tail / epoch bug (why this skill exists)

`ProcessScheduleItem` checks `len(ProgrammeStreams)==0` **before** the
"item ended before now" early return, so a *past* zero-stream programme sets
`prevItemIncomplete=true` without advancing the clock. On a fresh plan every
past item returns early, leaving `runningTime=0`. The pre-fix `anchorForItem`
returned that raw tail whenever `prevItemIncomplete` was set, so the first
schedulable item anchored at the **epoch**; all segments fell before
`now - WindowBufferSeconds`, were dropped, and `totalSegmentsAdded` stayed `0`
→ `ErrNoPlayableSchedule` → empty Redis.

Fixed form (keep a tail only when it is inside the retained window):

```go
func anchorForItem(epgStart float64, itemEnd time.Time, nowLocal time.Time, running float64, prevIncomplete bool) float64 {
	liveStart := float64(nowLocal.Unix() - int64(utils.GetPlannerSettings().WindowBufferSeconds))
	if prevIncomplete && running >= liveStart {
		return running
	}
	return anchorTimelineStart(epgStart, itemEnd, nowLocal, running)
}
```

## Verifying the fix end-to-end

1. Rebuild + restart the planner (`bin/planner` must be newer than the edit;
   `go version -m bin/planner` shows `vcs.modified=true` when built from a dirty
   tree — confirm it actually has your change).
2. Wait one tick (`PLANNER_INTERVAL`, default 60s) or a fresh boot reconcile.
3. Re-run this skill: expect `redis: N segments … gaps=0`, `VERDICT: PASS`.
4. Cross-check the log: `synched data` lines appear and `segments_emitted>0`.

## Cross-references

- Anchor/skip logic: `internal/planner/segment_processor.go`
  (`ProcessScheduleItem`, `anchorForItem`, `anchorTimelineStart`).
- Timeline key: `internal/planner/planner.go` `timelineKeyFor`.
- EPG fetch: `internal/api/partner_client.go` `GetEPGScheduleItemsFromXML`.
- Redis expiry/cleanup: `CleanupOldSegments`, `CleanupOldSegments` retention.
