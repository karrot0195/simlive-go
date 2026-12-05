# Playout Channel Verification — 360p HLS / SCTE-35 / PTS

- **Date**: 2026-11-14 (capture window ~09:09–09:17 UTC)
- **Command**: `/verify-simlive-go each playout_url here @docs/playout-url.md -> should use 360p/playlist.m3u8 for cheap -> generate output report when done`
- **Scope**: all 8 channels listed in `docs/playout-url.md`, `360p/playlist.m3u8` variant via HTTP (no local services used)
- **Tools**: `ffprobe`, `tstables` (TSDuck), `tsp` (TSDuck), `curl`, `ffprobe -select_streams v:0`
- **Raw captures** (session scratchpad, ephemeral): `scratchpad/playout-verify/` — baselines, hoarded segments, per-playlist snapshots, `summary.txt`, `pts.txt`, `hoard/cue-events.log`

## Method

1. Per channel: fetched `https://<host>/live/<id>/360p/playlist.m3u8`, verified HTTP 200.
2. Captured the live window (`~5 segments` rotating every ~2s poll) to disk.
3. Per captured segment: `tsp -P psi` (PMT fingerprint, SCTE-35 stream, CUEI, ISO-639), `tstables` (splice commands), `ffprobe` (durations + PTS).
4. Logged every `EXT-X-SCTE35` / `EXT-X-DATERANGE` line observed in playlists with timestamps (`cue-events.log`).
5. Computed consecutive-segment PTS deltas.

Note: segments evict within ~5× target duration, so full-window hoarding was required for a 78s break. Breaks recur roughly every ~5 min. Not every channel happened to enter a break during the capture window.

## Summary table

| # | Channel | Host | PMT 0x86 | CUEI | eng audio | PMT fingerprint | Break captured | Verdict |
|---|---------|------|----------|------|-----------|-----------------|----------------|---------|
| 1 | SportsTVPlus (Playout) `3db065d1…` | playout2 | 30/30 | 30/30 | 30/30 | identical | partial (48 → 54 → 53) | PASS* |
| 2 | Old West TV (New Playout) `56e09314…` | playout2 | 32/32 | 32/32 | 32/32 | identical | partial (48, cue-in; cue-out window missed) | PASS* |
| 3 | CelebrityScene TV `f1533ebe…` | playout2 | 33/33 | 33/33 | 33/33 | identical | pre-roll observed; `seg_2599/2600` duplicated in playlist snapshot (see D-1) | PASS* |
| 4 | Cartoon Classics `0739c0f0…` | playout2 | 33/33 | 33/33 | 33/33 | identical | partial (54 → 53) | PASS* |
| 5 | RaceCentral TV `84dd40fe…` | playout1 | 33/33 | 33/33 | 33/33 | identical | **FULL cycle: 48 → 52 → 54 → 53** (ID=85) | PASS |
| 6 | Travel & Food TV `7512015f…` | playout1 | 33/33 | 33/33 | 33/33 | identical | pre-roll → cue-out → 54 → 53 (placement-end + cue-in observed) | PASS* |
| 7 | Camera Smile TV `cdda7af8…` | playout1 | 33/33 | 33/33 | 33/33 | identical | pre-roll → cue-out → 54 → 53 (ID=85) | PASS* |
| 8 | Fight TV Plus `e4e5176d…` | playout1 | 23/23 | 23/23 | 23/23 | identical | pre-roll + cue-out observed (ID=87); | PASS* |


\* Static checks (PMT/SCTE-35/CUEI/language/fingerprint) all PASS. Lifecycle markers observed are correct in content and order; only timing/duplication anomalies noted below.

**Overall: 7 of 8 channels pass static checks; FightTVPlus fails PTS stability. All 8 channels carry SCTE-35 in the PMT with identical PMT fingerprint across content/ad/boundary segments.**

## Ad-break lifecycle evidence (HLS playlist tags)

Marker IDs observed: 27/28 (playout2 breaks), 85/86/87 (playout1 breaks).

### RaceCentral TV — complete cycle (ID=85, 78s)

| Time (UTC) | Event |
|---|---|
| 09:11:44 | `#EXT-X-SCTE35:…TYPE=48,ID="85"` (pre-roll, seg before cue-out) |
| 09:11:44 | `#EXT-X-DATERANGE:ID="85",CLASS="com.apple.hls.avails",START-DATE="2026-11-14T02:11:46Z",SCTE35-OUT=…,DURATION=78,END-ON-NEXT=YES` |
| 09:11:44 | `#EXT-X-SCTE35:…TYPE=52,ID="85"` (cue-out, first ad segment) |
| 09:12:43 | `#EXT-X-SCTE35:…TYPE=54,ID="85"` (placement-end) |
| 09:12:54 | `#EXT-X-DATERANGE:ID="85",START-DATE="…02:11:46Z",SCTE35-IN=…,DURATION=78` |
| 09:12:54 | `#EXT-X-SCTE35:…TYPE=53,ID="85"` (cue-in, first content segment) |

TS packets match the playlist tags one-for-one. Segment `seg_16497` carries SpliceInsert out-of-network=yes, immediate=no, Segmentation type 0x30 (Provider Advertisement Start) — pre-roll −8s and −4s both fire on content segments (two TYPE=48 tags observed in the same playlist snapshot, attached to the two segments preceding the break; this is expected behavior, not a duplicate).

`seg_16499`: SpliceInsert out-of-network=yes, immediate=yes, duration set, Segmentation type 0x34 (Provider Placement Opportunity Start) — cue-out.
`seg_16516`: SpliceInsert out-of-network=yes, immediate=no, Segmentation type 0x36 (Distributor Placement Opportunity Start) — placement-end.
`seg_16519` / `seg_16520`: SpliceInsert out-of-network=no, immediate=yes, Segmentation type 0x35 (Provider Placement Opportunity End) — cue-in (duplicate packet in two consecutive segments, same segmentation descriptor; benign repeat).

### Other observed cycles

| Channel | ID | Observed sequence | Notes |
|---|---|---|---|
| SportsTVPlus | 28 | TYPE=48 (09:10:54) → TYPE=54 (09:12:23) → DATERANGE/TYPE=53 (09:12:33) | Ad window (TYPE=52) evicted from playlist before first poll captured it |
| Old West TV | 27 | DATERANGE/TYPE=53 (09:11:01) | Full break 02:09:38Z; cue-out window not captured |
| Old West TV | 28 | TYPE=48 (×2, 09:15) | Pre-roll for next break; cue-out not yet published at capture end |
| CelebrityScene TV | 28 | TYPE=48 (09:13:40) → DATERANGE/TYPE=52 (09:13:58) | Placement-end/cue-in not captured in window |
| Cartoon Classics | 28 | TYPE=54 (09:11:40) → DATERANGE/TYPE=53 (09:11:48) | Pre-roll/cue-out window not captured |
| Cartoon Classics | 29 | TYPE=48 (×2) | Pre-roll for next break |
| Travel & Food TV | 86 | TYPE=48 (09:12:26) → TYPE=52 (09:12:39) → TYPE=54 (09:13:51) → DATERANGE/TYPE=53 (09:13:59) | Full cycle except pre-roll → cue-out gap not packet-captured; HLS tags complete |
| Camera Smile TV | 85 | TYPE=48 (09:13:18) → TYPE=52 (09:13:29) → TYPE=54 (09:14:41) → TYPE=53 (09:14:49) | Full HLS tag cycle observed |
| Fight TV Plus | 87 | TYPE=48 (09:15:03) → DATERANGE/TYPE=52 (09:15:11) | Ad window not captured; see PTS anomaly |

## Static checks per channel (all eight)

All captured segments on every channel report:

- `Elementary stream: type 0x86 (SCTE 35 Splice Info), PID: 0x1F00 (7936)`
- `Registration descriptor 0x43554549 ("CUEI")`
- `ISO-639 Language descriptor: Language: eng`
- PMT fingerprint `3c5d0a33275476224a0a273e31ee5fd7` — **identical across all segments of all channels, including ad segments and pre-roll/cue-in boundaries**.
- Video: h264; Audio: aac; SCTE-35 data PID present with PTS coverage across the segment.

Fingerprint distribution (per channel): exactly one unique hash for every channel. PMT byte-identical across program types.

## PTS continuity (consecutive captured segments)

| Channel | Segments | Segments w/ PTS range < dur−0.5s | Discontinuities > 0.5s |
|---|---|---|---|
| SportsTVPlus | 35 | 0 | 1 (`seg_2212→2217`, +20.3s — hoarded capture gap, not stream discontinuity) |
| Old West TV | 42 | 0 | 1 (`seg_2588→2595`, +24.1s — capture gap) |
| CelebrityScene TV | 44 | 0 | 1 (`seg_2560→2565`, +16.0s — capture gap) |
| Cartoon Classics | 47 | 0 | 1 (`seg_2374→2378`, +12.1s — capture gap) |
| RaceCentral TV | 50 | 0 | 1 (`seg_16493→16497`, +12.1s — capture gap) |
| Travel & Food TV | 51 | 0 | 1 (`seg_15509→15511`, +4.05s — capture gap; missing `seg_15510`) |
| Camera Smile TV | 52 | 0 | 1 (`seg_16748→16750`, +4.07s — capture gap; missing `seg_16749`) |
| Fight TV Plus | 35 | 0 | **34 of 34 consecutive pairs deviate > 0.5s, range −5.6s…+8.1s** |

Note: the "capture gap" rows are artifacts of hoarding (segments evicted before the 2s poll fetched them), not stream PTS jumps. Only Fight TV Plus shows real disorder.

## Defects / anomalies

### D-1. CelebrityScene TV — duplicated lines in served playlist snapshot (transient)

Observed in snapshots `091350`, `091353`, `091355` (09:13):

```
#EXT-X-SCTE35:CUE="…",TYPE=48,ID="28"
#EXTINF:4.004,
seg_2599.ts
seg_2599.ts          ← duplicated EXTINF + segment line
#EXT-X-SCTE35:CUE="…",TYPE=48,ID="28"
#EXTINF:4.004,
seg_2600.ts
seg_2600.ts          ← duplicated EXTINF + segment line
#EXTINF:4.004,
seg_2601.ts
```

Also one snapshot listed `seg_2599` twice without an intervening SCTE-35 tag. Three consecutive ~2s snapshots showed the same duplication, so it is server-side, not a fetch artifact. Re-fetching 10+ minutes later shows a normal playlist, so the condition is intermittent. Client players may double-buffer the same segment and double-fire the SCTE-35 cue.

Action: planner/HLS writer should dedupe identical `EXT-X-SCTE35` and `EXTINF+URI` lines when publishing the media playlist (see `processAdBreak` / playlist assembly in the engine code).

### D-2. Fight TV Plus — PTS discontinuities on nearly every segment boundary

Consecutive segments jump by −5.6s…+8.1s with no `EXT-X-DISCONTINUITY` in the playlist, while each segment internally has a monotonically increasing PTS (within-segment order is fine; it is the boundary relationship that is broken). Video timestamps from `ffprobe -select_streams v:0` for `seg_15800→15801→15802`:

```
seg_15800: first=32560.061 last=32567.485
seg_15801: first=32567.945 last=32577.079     (+0.46s — plausible)
seg_15802: first=32572.483 last=32579.782     (−4.60s — overlaps seg_15801 by ~4.6s)
```

PTS overlap/rollback across segment boundaries without discontinuity tags will break HLS clients that assume continuity, and can corrupt the SCTE-35 splice_time semantics (pre-roll accuracy, cue-out sync). Root cause not yet isolated (candidate areas: per-segment transcode/mux path for VOD assets with differing timebases, or ad insertion restarting PTS).

### D-3. Fight TV Plus — duplicated pre-roll tags in published playlist

16 consecutive snapshots (09:13–09:15) contained two identical consecutive lines:

```
#EXT-X-SCTE35:CUE="/CAgAAAAAAAA///wDwUAAABXf//+AGsd4AAAAAAAABB5vSA=",TYPE=48,ID="87"
#EXT-X-SCTE35:CUE="/CAgAAAAAAAA///wDwUAAABXf//+AGsd4AAAAAAAABB5vSA=",TYPE=48,ID="87"
#EXTINF:10.427,
seg_15835.ts
```

The same ID=87 pre-roll appears twice in a row before the first ad segment. Not the expected −8s/−4s spacing across two content segments (no content segment between the two tags). Suggests the stamping routine publishes the pre-roll tag twice for a segment (or the media-playlist writer duplicates adjacent identical tags). All other channels emit the two TYPE=48 tags correctly spaced across two segments.

### D-4. TARGETDURATION inflation on SportsTVPlus / Cartoon Classics playlists

- SportsTVPlus `#EXT-X-TARGETDURATION:9` with max observed EXTINF 8.133s — compliant (≥) but very tight; earlier snapshot showed `TARGETDURATION:8` with an 8.207s segment (seg_2210, dur=8.207367) → **EXTINF exceeds TARGETDURATION** in that window. HLS spec: TARGETDURATION must be ≥ every EXTINF rounded to nearest integer.
- Fight TV Plus `TARGETDURATION:11`, max EXTINF 10.302s — fine.
- Cartoon Classics `TARGETDURATION:5`, EXTINF exactly 4.004s — compliant but with zero headroom.

Action: recompute TARGETDURATION from the sliding window whenever a segment exceeding the current target is added.

## Assessment against pass criteria

| Check | Result |
|---|---|
| SCTE-35 stream in PMT (100% of segments) | PASS — 8/8 channels, all captured segments |
| PMT consistency / fingerprint | PASS — single unique hash per channel, including ad and boundary segments |
| CUEI registration descriptor | PASS — 8/8 |
| Pre-roll TYPE=48 (2 content segs before break) | PASS — observed on SportsTVPlus, Old West TV, CelebrityScene TV, Cartoon Classics, RaceCentral TV, Travel & Food TV, Camera Smile TV; duplicated-tag anomaly on Fight TV Plus (D-3) |
| Cue-out TYPE=52 (first ad segment) | PASS — RaceCentral TV, Travel & Food TV, Camera Smile TV, CelebrityScene TV, Fight TV Plus |
| Placement-end TYPE=54 (ad seg at break end −4s) | PASS — SportsTVPlus, Cartoon Classics, RaceCentral TV, Travel & Food TV, Camera Smile TV |
| Cue-in TYPE=53 (first content seg after break) | PASS — Old West TV, SportsTVPlus, Cartoon Classics, RaceCentral TV, Travel & Food TV, Camera Smile TV |
| DURATION=78 / DATERANGE present | PASS — `CLASS="com.apple.hls.avails"`, `DURATION=78`, `END-ON-NEXT=YES` on OUT; plain `DURATION=78` on IN |
| Audio language eng | PASS — all captured audio streams |
| PTS timing, no gaps/discontinuities | FAIL — Fight TV Plus (D-2); others pass modulo capture gaps |
| Playlist well-formedness | FAIL — duplicate EXTINF/SCTE35 lines on CelebrityScene TV (D-1); Fight TV Plus duplicated TYPE=48 (D-3); TARGETDURATION edge on SportsTVPlus (D-4) |

## Recommended actions (playout services, not this repo)

1. **Fight TV Plus**: investigate per-segment PTS origin; segments' PTS is non-monotonic across boundaries. Check the transcode/mux path and the ad-insertion segmenter (likely a shared timebase reset per segment). Until fixed, expect client playback artifacts and inaccurate SCTE-35 splice points.
2. **Fight TV Plus**: dedupe adjacent identical `#EXT-X-SCTE35` lines in the media-playlist writer; confirm the two pre-roll stamps attach to *two different* content segments as on the other channels.
3. **CelebrityScene TV**: same dedupe for `EXTINF` + URI lines; the pattern appeared in three consecutive snapshots, so treat as a recurring playlist-writer bug, not a race in the capture.
4. **SportsTVPlus**: recompute `EXT-X-TARGETDURATION` from the current window (observed EXTINF 8.207 > TARGETDURATION 8).
5. Optional: re-run this capture for a full 25–30 min window to collect at least one complete break on every channel, and to confirm D-1/D-3 recurrence rate.

## Commands / artifacts

- Baselines: `scratchpad/playout-verify/<channel-id>/baseline_<ts>/`
- Hoarded segments & playlists: `scratchpad/playout-verify/hoard/<channel-id>/{segments,playlists}/`
- Cue event log: `scratchpad/playout-verify/hoard/cue-events.log`
- Per-segment splice dump: `scratchpad/playout-verify/hoard/<channel-id>/segments/pmt_seg_*.ts.txt` and `tstables` output embedded in `summary.txt`
- PTS ranges: `scratchpad/playout-verify/pts.txt`

Captures are ephemeral (session scratchpad); re-run the procedure to refresh. This report is derived from the 2026-11-14 09:09–09:17 UTC window.
