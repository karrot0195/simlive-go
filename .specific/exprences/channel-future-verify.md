# channel-future-verify — Experience

## 2026-12-05: created after the channel 84dd40fe stale-tail/epoch incident

- Symptom was "planner prepares but `zcard simlive:timeline:<id>` = 0" and
  `planning progress ... segments_emitted:0 running_time:"15:51:23"` while the
  EPG's last programme ended `00:55` next day. The clock was ~9h short because
  it started at the **epoch**, not the live edge.
- Diagnosis shortcut: render the planner's `running_time` against the EPG grid.
  A constant multi-hour deficit (and `Unix 0` showing as local `07:00` in +07)
  means the anchor, not the asset, is wrong.
- Root cause chain: the no-streams check runs BEFORE the "ended before now"
  early return, so a *past* zero-stream programme (index 8, `04:54–06:21`) set
  `prevItemIncomplete=true` while `runningTime` was still `0`. Pre-fix
  `anchorForItem` then returned the raw `0` tail → every segment before
  `now-120s` → dropped → `ErrNoPlayableSchedule`. Model this ordering exactly in
  any simulation (streams-first), or the buggy comparison won't reproduce.
- Fix: `anchorForItem` keeps a tail only if `running >= now - WindowBufferSeconds`.
  Regression test added in `segment_processor_test.go`.
- The running `bin/planner` was NOT from the checked-out tree (`vcs.modified`,
  log strings found only in a dangling git blob). Lesson: verify the binary
  matches source before trusting a "still broken" result — rebuild + restart,
  then confirm `segments_emitted>0` and `synched data` lines.
- After rebuild (18:14) the channel emitted 5000+ segments, `gaps=0`,
  reaching the horizon. The verification script reproduces the pre-fix epoch
  anchor as a contrast (`buggy: pre-fix anchor -> 07:00:00`).

## Next improvements

- Add a `--watch` mode that re-checks until the timeline reaches the horizon.
- Read `WindowBufferSeconds`/interval from the planner binary's env instead of a
  hardcoded default 120.
- Optionally pull the last `running_time` from `logs/planner.log` and compare to
  the simulated anchor to detect a live binary that predates the fix.
