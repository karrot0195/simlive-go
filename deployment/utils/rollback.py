"""Manual rollback of a previously deployed app from its on-host backup.

Usage (via rollout.py menu, or directly):
    python3 -m deployment.rollback --list --host 1.2.3.4
    python3 -m deployment.rollback --app api --host 1.2.3.4
"""

from __future__ import annotations

import argparse
import sys

from .config import ConfigError, load_or_survey
from .health import wait_active
from .ssh import conn_from, q, ssh


def list_backups(cfg: Config, host: str) -> list[str]:
    conn = conn_from(cfg, host)
    result = ssh(
        conn,
        f"ls -1 {q(cfg.remote.backup_dir)} 2>/dev/null || true",
        timeout=30,
    )
    return [ln.strip() for ln in (result.stdout or "").splitlines() if ln.strip()]


def restore_app(cfg: Config, host: str, app: str, log=print) -> bool:
    """Restore one app from backup and restart its service. False on failure."""
    conn = conn_from(cfg, host)
    service = cfg.remote.service_pattern.format(app=app)
    remote_app = f"{cfg.remote.bin_dir}/{app}"
    remote_backup = f"{cfg.remote.backup_dir}/{app}"

    log(f"[rollback] {app} @ {host}")
    check = ssh(conn, f"test -f {q(remote_backup)}", timeout=30)
    if check.returncode != 0:
        log(f"  ! no backup found at {remote_backup}")
        return False

    restore = ssh(
        conn,
        f"cp -a {q(remote_backup)} {q(remote_app)} && "
        f"chmod +x {q(remote_app)} && "
        f"systemctl restart {q(service)}",
        timeout=60,
    )
    if restore.returncode != 0:
        log(f"  ! restore/restart failed: {restore.stderr.strip()}")
        return False
    if not wait_active(conn, service, cfg.health.timeout_seconds):
        log(f"  ! {service} not active after restore")
        return False
    log("  ✓ restored from backup; service active")
    return True


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Roll back a deployed app from backup")
    parser.add_argument("--host", required=True, help="VM IP or hostname")
    parser.add_argument("--app", help="app to restore (omit with --list)")
    parser.add_argument("--list", action="store_true", help="list available backups")
    parser.add_argument("--yes", action="store_true", help="skip confirmation")
    args = parser.parse_args(argv)

    try:
        cfg = load_or_survey()
    except ConfigError as e:
        print(f"config error: {e}", file=sys.stderr)
        return 2

    if args.list or not args.app:
        backups = list_backups(cfg, args.host)
        if not backups:
            print(f"no backups in {cfg.remote.backup_dir} on {args.host}")
        else:
            print(f"backups on {args.host}:")
            for name in backups:
                print(f"  {name}")
        if not args.app:
            return 0

    if not args.yes:
        answer = input(f"Restore '{args.app}' from backup on {args.host}? [y/N]: ")
        if answer.strip().lower() not in ("y", "yes"):
            print("aborted")
            return 1

    return 0 if restore_app(cfg, args.host, args.app) else 1


if __name__ == "__main__":
    sys.exit(main())
