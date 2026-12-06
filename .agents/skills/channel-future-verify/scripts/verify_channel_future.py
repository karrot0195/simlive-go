#!/usr/bin/env python3
"""Verify a channel can be planned into the future from real EPG + Redis data.

This is a read-only diagnostic. It answers: "for channel X right now, will the
planner produce timeline coverage from the live edge forward?" and, if not,
which stage broke:

  1. EPG fetch     - does the upstream XML EPG return programmes for the date?
  2. EPG shape     - how many programmes have <stream>, which ones cover "now"
  3. Anchor sim    - replays the planner's anchor/skip rules to show where the
                     clock starts (epoch / stale tail / live edge / EPG grid)
  4. Redis state   - actual emitted coverage: count, first segment vs now,
                     gaps, how far forward it reaches

The anchor simulation mirrors internal/planner/segment_processor.go:
  - items whose end < now return before touching prevItemIncomplete
  - items with no streams set prevItemIncomplete = true and do not advance
  - anchorForItem keeps a tail only if it is inside now - WindowBufferSeconds

Dependencies: python3 stdlib + redis-cli. No pip packages.
"""

import argparse
import datetime as dt
import json
import os
import re
import subprocess
import sys
import urllib.request
import xml.etree.ElementTree as ET
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[4]
XML_TIME = "%Y%m%d%H%M%S %z"
DEFAULT_BUFFER = 120
DEFAULT_HORIZON = "end-of-day"


# ---------------------------------------------------------------- config


def read_env_value(key: str, default: str | None = None) -> str | None:
    if os.environ.get(key):
        return os.environ[key]
    env_file = REPO_ROOT / ".env"
    if env_file.is_file():
        for line in env_file.read_text().splitlines():
            m = re.match(rf"^\s*{re.escape(key)}\s*=\s*(.+?)\s*$", line)
            if m:
                return m.group(1).strip().strip('"').strip("'")
    return default


def partner_base_url(cli_arg: str | None) -> str | None:
    if cli_arg:
        return cli_arg.rstrip("/")
    if os.environ.get("EPG_API_URL"):
        return os.environ["EPG_API_URL"].rstrip("/")
    partner_yaml = REPO_ROOT / "partner.yaml"
    if partner_yaml.is_file():
        for line in partner_yaml.read_text().splitlines():
            m = re.match(r"^\s*base_url:\s*(.+?)\s*$", line)
            if m:
                return m.group(1).strip().strip('"').strip("'").rstrip("/")
    return None

def local_tz_offset() -> str:
    off = dt.datetime.now().astimezone().utcoffset() or dt.timedelta(0)
    total = int(off.total_seconds())
    sign = "+" if total >= 0 else "-"
    total = abs(total)
    return f"{sign}{total // 3600:02d}:{(total % 3600) // 60:02d}"


def split_addr(addr: str) -> tuple[str, str]:
    addr = re.sub(r"^redis://", "", addr.strip())
    if ":" in addr:
        host, port = addr.rsplit(":", 1)
        return host, port
    return addr, "6379"


# ---------------------------------------------------------------- data


def fetch_epg(base_url: str, channel: str, date: str, tz: str) -> str:
    url = f"{base_url}/common/channel/epg/{channel}?%24include_metadata=true&date={date}&tz={tz.replace(':', '%3A')}"
    req = urllib.request.Request(url, headers={"User-Agent": "simlive-channel-future-verify"})
    with urllib.request.urlopen(req, timeout=30) as resp:
        return resp.read().decode("utf-8", "replace")


def parse_programmes(xml_text: str) -> list[dict]:
    root = ET.fromstring(xml_text)
    out = []
    for p in root.findall("programme"):
        start = p.get("start", "")
        stop = p.get("stop", "")
        try:
            start_dt = dt.datetime.strptime(start, XML_TIME)
            stop_dt = dt.datetime.strptime(stop, XML_TIME)
        except ValueError:
            continue
        streams = [s.get("stream_id", "") for s in p.findall("stream")]
        ads = p.findall("ads")
        title = (p.findtext("title") or "").strip()
        out.append(
            {
                "title": title,
                "start": start_dt,
                "stop": stop_dt,
                "streams": [s for s in streams if s],
                "ads": len(ads),
            }
        )
    return out


def read_timeline(addr: str, channel: str) -> list[dict]:
    host, port = split_addr(addr)
    key = f"simlive:timeline:{channel}"
    proc = subprocess.run(
        ["redis-cli", "-h", host, "-p", port, "--raw", "zrange", key, "0", "-1", "withscores"],
        capture_output=True,
        text=True,
    )
    if proc.returncode != 0:
        sys.exit(f"redis-cli failed: {proc.stderr.strip()}")
    raw = proc.stdout.splitlines()
    rows = []
    # --raw withscores yields member(json) then score, alternating.
    for i in range(0, len(raw) - 1, 2):
        member, score = raw[i], raw[i + 1]
        try:
            seg = json.loads(member)
            seg["_score"] = float(score)
        except (json.JSONDecodeError, ValueError):
            continue
        rows.append(seg)
    return rows


def dedupe_and_sort(rows: list[dict]) -> list[dict]:
    seen = set()
    out = []
    for seg in rows:
        key = (seg.get("sequence"), seg.get("storage_path"))
        if key in seen:
            continue
        seen.add(key)
        out.append(seg)
    out.sort(key=lambda s: (s.get("running_time", s.get("_score", 0)), s.get("sequence", 0)))
    return out


# ---------------------------------------------------------------- logic


def simulate_anchor(programmes, now, buffer_s, initial_running, initial_incomplete=False, buggy=False):
    """Replay the planner anchor/skip rules; return per-item (item,reason,clock,incomplete).

    buggy=True models the pre-fix anchorForItem, which returned the raw tail
    whenever prevIncomplete was set (no live-edge floor). That is how a fresh
    plan with a zero-stream programme started near the epoch.
    """
    live_edge = now - dt.timedelta(seconds=buffer_s)
    running = initial_running  # datetime | None
    incomplete = initial_incomplete
    trace = []
    for p in programmes:
        # ProcessScheduleItem checks ProgrammeStreams BEFORE the end<now early
        # return, so even a PAST zero-stream programme sets prevItemIncomplete.
        if not p["streams"]:
            incomplete = True
            trace.append((p, "skip:no-streams", running, incomplete))
            continue
        if p["stop"] < now:
            trace.append((p, "skip:ended-before-now", running, incomplete))
            continue  # returns before touching prevItemIncomplete
        if incomplete:
            if buggy:
                anchor = running if running is not None else dt.datetime.fromtimestamp(0, now.tzinfo)
                reason = "keep-tail:buggy(stale)"
            elif running is not None and running >= live_edge:
                anchor = running
                reason = "keep-tail"
            else:
                anchor = running
                if anchor is None or p["start"] > anchor:
                    anchor = p["start"]
                if live_edge > anchor and live_edge < p["stop"]:
                    anchor = live_edge
                reason = "re-anchor:stale-tail"
        else:
            anchor = running
            if anchor is None or p["start"] > anchor:
                anchor = p["start"]
            if live_edge > anchor and live_edge < p["stop"]:
                anchor = live_edge
            reason = "re-anchor"
        trace.append((p, reason, anchor, False))
        # Assume the asset fills the slot; the planner advances to itemEnd.
        running = max(anchor, p["stop"])
        incomplete = running < p["stop"]
    return trace, live_edge


def coverage_report(segs, now, horizon):
    if not segs:
        return {"count": 0}
    first = segs[0]
    last = segs[-1]
    first_rt = first.get("running_time", first.get("_score", 0))
    last_rt = last.get("running_time", last.get("_score", 0))
    last_end = last.get("media_end", last_rt)
    gaps = []
    for prev, cur in zip(segs, segs[1:]):
        prev_end = prev.get("media_end", prev.get("running_time", 0))
        cur_start = cur.get("media_start", cur.get("running_time", 0))
        if cur_start - prev_end > 10:
            gaps.append((prev_end, cur_start))
    def to_dt(ts):
        return dt.datetime.fromtimestamp(ts, now.tzinfo)
    return {
        "count": len(segs),
        "first": to_dt(first_rt),
        "last": to_dt(last_rt),
        "last_end": to_dt(last_end),
        "gaps": [(to_dt(a), to_dt(b)) for a, b in gaps],
        "reaches_horizon": to_dt(last_end) >= horizon - dt.timedelta(seconds=60),
        "covers_now": first_rt <= now.timestamp() <= last_end + 1,
    }


# ---------------------------------------------------------------- main


def main() -> int:
    ap = argparse.ArgumentParser(description="Verify a channel plans into the future (real data).")
    ap.add_argument("--channel", required=True, help="channel/playout id")
    ap.add_argument("--date", help="EPG date YYYY-MM-DD (default: local today)")
    ap.add_argument("--redis-addr", help="host:port (default $REDIS_ADDR / .env)")
    ap.add_argument("--epg-url", help="partner base URL (default partner.yaml / $EPG_API_URL)")
    ap.add_argument("--buffer", type=int, default=DEFAULT_BUFFER, help="WindowBufferSeconds (default 120)")
    ap.add_argument("--horizon", default=DEFAULT_HORIZON, help="'end-of-day' or 'HH:MM'")
    ap.add_argument("--json", action="store_true", help="machine-readable output")
    ap.add_argument("--strict", action="store_true", help="treat warnings (horizon lag) as failures")
    args = ap.parse_args()

    now = dt.datetime.now().astimezone()
    tz = local_tz_offset()
    date = args.date or now.strftime("%Y-%m-%d")
    base_url = partner_base_url(args.epg_url)

    if base_url is None:
        print("Missing partner URL", file=sys.stderr)
        return 1

    addr = args.redis_addr or read_env_value("REDIS_ADDR") or "localhost:6379"

    if args.horizon == "end-of-day":
        horizon = now.replace(hour=23, minute=59, second=59, microsecond=0)
    else:
        hh, mm = args.horizon.split(":")
        horizon = now.replace(hour=int(hh), minute=int(mm), second=0, microsecond=0)

    report = {
        "channel": args.channel,
        "date": date,
        "now": now,
        "tz": tz,
        "epg_url": base_url,
        "redis": addr,
        "buffer": args.buffer,
        "horizon": horizon,
    }

    # 1. EPG
    try:
        xml_text = fetch_epg(base_url, args.channel, date, tz)
        programmes = parse_programmes(xml_text)
        report["epg_ok"] = True
        report["programmes"] = len(programmes)
    except Exception as exc:  # noqa: BLE001 - surface any fetch/parse error
        report["epg_ok"] = False
        report["epg_error"] = str(exc)
        programmes = []

    if programmes:
        no_stream = [p for p in programmes if not p["streams"]]
        covering_now = [p for p in programmes if p["start"] <= now < p["stop"]]
        future = [p for p in programmes if p["start"] > now]
        report["no_stream_count"] = len(no_stream)
        report["no_stream_past"] = [
            {"title": p["title"], "start": p["start"].isoformat(), "stop": p["stop"].isoformat()}
            for p in no_stream
            if p["stop"] < now
        ]
        report["covers_now"] = [
            {"title": p["title"], "start": p["start"].isoformat(), "stop": p["stop"].isoformat()}
            for p in covering_now
        ]
        report["future_after_now"] = len(future)

    # 2. Redis timeline
    try:
        rows = read_timeline(addr, args.channel)
        segs = dedupe_and_sort(rows)
        report["redis_ok"] = True
        report["timeline"] = coverage_report(segs, now, horizon)
    except SystemExit as exc:
        report["redis_ok"] = False
        report["redis_error"] = str(exc)
        segs = []

    # 3. Anchor simulation
    if programmes:
        last_state_running = None
        if segs:
            last_state_running = dt.datetime.fromtimestamp(
                segs[-1].get("media_end", segs[-1].get("running_time", 0)), now.tzinfo
            )
        # Fresh-plan simulation (no prior tail): this is what runs when Redis is
        # empty or the day was just flushed, the case that regressed.
        trace, live_edge = simulate_anchor(programmes, now, args.buffer, None)
        report["live_edge"] = live_edge
        first_active = next((t for t in trace if not t[1].startswith("skip")), None)
        if first_active:
            p, reason, anchor, _ = first_active
            report["first_active"] = {
                "title": p["title"],
                "start": p["start"].isoformat(),
                "stop": p["stop"].isoformat(),
                "anchor": anchor.isoformat() if anchor else None,
                "reason": reason,
                "anchored_at_live_edge_or_later": bool(anchor and anchor >= live_edge),
            }

            # Contrast with the pre-fix logic to make the regression visible.
            buggy_trace, _ = simulate_anchor(programmes, now, args.buffer, None, buggy=True)
            buggy_first = next((t for t in buggy_trace if not t[1].startswith("skip")), None)
            if buggy_first:
                _, _, buggy_anchor, _ = buggy_first
                report["buggy_comparison"] = {
                    "anchor": buggy_anchor.isoformat() if buggy_anchor else None,
                    "behind_live_edge": bool(buggy_anchor and buggy_anchor < live_edge),
                    "would_emit": bool(buggy_anchor and buggy_anchor >= live_edge),
                }
        report["anchor_trace"] = [
            {
                "title": p["title"],
                "window": f"{p['start']:%H:%M:%S}-{p['stop']:%H:%M:%S}",
                "streams": len(p["streams"]),
                "action": reason,
                "clock": a.isoformat() if a else None,
            }
            for p, reason, a, _ in trace
        ]

    # 4. Verdict. Hard problems fail; transient/informational ones only fail
    # under --strict (a plan in flight legitimately lags the horizon).
    problems = []
    warnings = []
    if not report.get("epg_ok"):
        problems.append("EPG fetch/parse failed")
    elif not programmes:
        problems.append("EPG returned zero programmes for the date")
    if report.get("epg_ok") and programmes and not report.get("covers_now") and not report.get("future_after_now"):
        problems.append("EPG has no programme covering now or in the future")
    if not report.get("redis_ok"):
        problems.append("Redis timeline could not be read")
    if report.get("redis_ok") and report["timeline"].get("count", 0) == 0:
        problems.append("timeline zset is EMPTY (planner emitted no segments)")
    if report.get("redis_ok") and report["timeline"].get("count", 0) > 0:
        tl = report["timeline"]
        if tl["gaps"]:
            problems.append(f"timeline has {len(tl['gaps'])} gap(s) > 10s")
        if not tl["reaches_horizon"]:
            warnings.append(
                f"timeline reaches only {tl['last_end']:%H:%M:%S}, short of horizon {horizon:%H:%M:%S} "
                "(ok while a plan is still running)"
            )
        if not tl["covers_now"]:
            problems.append("timeline does not cover the current time")
    fa = report.get("first_active")
    if fa and not fa["anchored_at_live_edge_or_later"]:
        problems.append(
            f"first schedulable item anchors BEHIND the live edge ({fa['anchor']} < {report['live_edge'].isoformat()}); "
            "segments will be filtered out (stale-tail regression)"
        )
    if report.get("no_stream_count"):
        warnings.append(
            f"{report['no_stream_count']} EPG programme(s) have no <stream> (sets prevItemIncomplete; "
            "harmless unless the first active item anchors stale)"
        )

    if args.strict:
        problems.extend(warnings)
    report["problems"] = problems
    report["warnings"] = warnings
    report["verdict"] = "PASS" if not problems else "FAIL"

    if args.json:
        def default(o):
            if isinstance(o, dt.datetime):
                return o.isoformat()
            if isinstance(o, Path):
                return str(o)
            return str(o)

        print(json.dumps(report, indent=2, default=default))
        return 0 if report["verdict"] == "PASS" else 1

    # human summary
    print(f"channel : {args.channel}")
    print(f"now     : {now:%Y-%m-%d %H:%M:%S %z}  (live edge {report.get('live_edge', now - dt.timedelta(seconds=args.buffer)):%H:%M:%S})")
    print(f"epg     : {base_url}  programmes={report.get('programmes', 0)}  tz={tz}")
    if programmes:
        print(f"          covering-now={len(report['covers_now'])}  future={report['future_after_now']}  "
              f"no-stream={report['no_stream_count']} (past {len(report['no_stream_past'])})")
        for p in report["no_stream_past"]:
            print(f"          ! zero-stream past programme: {p['start']} -> {p['stop']}")
    if report.get("first_active"):
        fa = report["first_active"]
        print(f"anchor  : first active '{fa['title']}' {fa['start'][11:19]}-{fa['stop'][11:19]}"
              f" -> {fa['reason']} @ {(fa['anchor'] or '')[11:19]}")
    if report.get("buggy_comparison"):
        bc = report["buggy_comparison"]
        state = "EMPTY (bug reproduced)" if not bc["would_emit"] else "would emit"
        print(f"buggy   : pre-fix anchor -> {(bc['anchor'] or '')[11:19]} behind_live_edge={bc['behind_live_edge']} ({state})")
    if report.get("redis_ok"):
        tl = report["timeline"]
        if tl["count"] == 0:
            print("redis   : timeline EMPTY")
        else:
            print(f"redis   : {tl['count']} segments  {tl['first']:%H:%M:%S} -> {tl['last_end']:%H:%M:%S}  "
                  f"gaps={len(tl['gaps'])}  reaches_horizon={tl['reaches_horizon']}")
            for a, b in tl["gaps"]:
                print(f"          gap {a:%H:%M:%S} -> {b:%H:%M:%S} ({int((b - a).total_seconds())}s)")

    print()
    if report["verdict"] == "PASS":
        print("VERDICT: PASS")
    else:
        print("VERDICT: FAIL")
        for p in problems:
            print(f"  - {p}")
    for w in report["warnings"]:
        print(f"  ~ {w}")
    return 0 if report["verdict"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
