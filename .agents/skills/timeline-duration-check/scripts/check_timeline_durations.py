#!/usr/bin/env python3
"""Check simlive Redis timeline for HLS .ts segments whose duration != 4s.

Reads simlive:timeline:<session-id> (a zset of JSON segment entries), groups
entries by source stream (storage_path prefix before "{rendition}"), dedupes
duplicate entries, orders by running_time, and reports streams containing
consecutive non-4s segments.

Uses redis-cli under the hood (no redis-py dependency).
"""

import argparse
import json
import os
import re
import subprocess
import sys
from pathlib import Path

EXPECTED_DEFAULT = 4.003989  # duration of aligned 4s segments in this project


def load_redis_addr(cli_arg: str | None) -> str:
    if cli_arg:
        return cli_arg
    if os.environ.get("REDIS_ADDR"):
        return os.environ["REDIS_ADDR"]
    env_file = Path(__file__).resolve().parents[3] / ".env"
    if env_file.is_file():
        for line in env_file.read_text().splitlines():
            m = re.match(r"^\s*REDIS_ADDR\s*=\s*(\S+)\s*$", line)
            if m:
                return m.group(1)
    return "localhost:6379"


def split_host_port(addr: str) -> tuple[str, str]:
    addr = addr.strip()
    addr = re.sub(r"^redis://", "", addr)
    if ":" in addr:
        host, port = addr.rsplit(":", 1)
        return host, port
    return addr, "6379"


def redis_zrange(host: str, port: str, key: str, db: str | None = None) -> list[str]:
    cmd = ["redis-cli", "-h", host, "-p", str(port)]
    if db is not None:
        cmd += ["-n", str(db)]
    cmd += ["zrange", key, "0", "-1"]
    out = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if out.returncode != 0:
        sys.exit(f"redis-cli failed: {out.stderr.strip()}")
    if out.stdout.startswith("(error)"):
        sys.exit(f"redis-cli error: {out.stdout.strip()}")
    return [l for l in out.stdout.splitlines() if l.strip()]


def stream_of(storage_path: str) -> str:
    parts = storage_path.split("/")
    try:
        i = parts.index("{rendition}")
        return "/".join(parts[:i])
    except ValueError:
        return storage_path


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("session_id", help="Session/channel UUID, e.g. 3db065d1-269e-45d6-95fc-0ad3f0adcf67")
    p.add_argument("--redis-addr", help="host:port (default: $REDIS_ADDR, else .env, else localhost:6379)")
    p.add_argument("--db", help="Redis logical DB number")
    p.add_argument("--key-prefix", default="simlive:timeline:", help="Default: simlive:timeline:")
    p.add_argument("--expected", type=float, default=EXPECTED_DEFAULT, help="Expected 4s segment duration")
    p.add_argument("--tolerance", type=float, default=0.01, help="Abs tolerance around expected duration")
    p.add_argument("--min-run", type=int, default=2, help="Report runs of at least N consecutive non-4s segments")
    p.add_argument("--max-run-segments", type=int, default=8, help="Max segments to print per run")
    p.add_argument("--fail-on-findings", action="store_true", help="Exit 1 if any stream has a run >= --min-run")
    args = p.parse_args()

    host, port = split_host_port(load_redis_addr(args.redis_addr))
    key = args.key_prefix + args.session_id
    members = redis_zrange(host, port, key, args.db)
    if not members:
        print(f"No entries in {key} (host={host} port={port})")
        return 0

    streams: dict[str, list[dict]] = {}
    bad = 0
    for raw in members:
        try:
            o = json.loads(raw)
        except json.JSONDecodeError:
            bad += 1
            continue
        streams.setdefault(stream_of(o.get("storage_path", "")), []).append(o)

    def is4(d: float) -> bool:
        return abs(d - args.expected) <= args.tolerance

    flagged = 0
    print(f"key={key} entries={len(members)} unparseable={bad} streams={len(streams)}\n")
    for stream, items in sorted(streams.items()):
        # Dedupe repeated ad-break marker rows (same sequence+storage_path), keep last.
        dedup = {(o.get("sequence"), o.get("storage_path")): o for o in items}
        items = sorted(dedup.values(), key=lambda o: (o.get("running_time") or 0, o.get("sequence") or 0))

        non4 = [o for o in items if not is4(o.get("duration", 0))]
        runs: list[list[dict]] = []
        cur: list[dict] = []
        for o in items:
            if not is4(o.get("duration", 0)):
                cur.append(o)
            elif cur:
                runs.append(cur)
                cur = []
        if cur:
            runs.append(cur)
        long_runs = [r for r in runs if len(r) >= args.min_run]

        pairs = sum(max(0, len(r) - 1) for r in long_runs)
        status = "FAIL" if long_runs else "ok"
        if long_runs:
            flagged += 1
        print(f"[{status}] {stream}")
        print(f"    entries={len(items)} non4s={len(non4)} consecutive_pairs={pairs} longest_run={max((len(r) for r in runs), default=0)}")
        for r in long_runs[:5]:
            shown = r[: args.max_run_segments]
            desc = ", ".join(f"seq {o.get('sequence')} {o.get('storage_path','')} {o.get('duration',0):.3f}s" for o in shown)
            if len(r) > len(shown):
                desc += f", ... (+{len(r) - len(shown)} more)"
            print(f"    run({len(r)}): {desc}")
        if len(long_runs) > 5:
            print(f"    ... and {len(long_runs) - 5} more run(s)")
        print()

    if flagged:
        print(f"RESULT: {flagged} stream(s) contain >= {args.min_run} consecutive non-4s .ts segments")
        return 1 if args.fail_on_findings else 0
    print("RESULT: no stream contains consecutive non-4s .ts segments")
    return 0


if __name__ == "__main__":
    sys.exit(main())
