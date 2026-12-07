"""Interactive deployment menu (entry: deployment/rollout.py)."""

from __future__ import annotations

import argparse
import sys

from .batch import run_session
from .config import Config, ConfigError, load_or_survey
from .inventory import Vm, list_apps, list_vms, manual_hosts
from .ssh import Conn, conn_from


def _choose_vms() -> list[Vm]:
    try:
        vms = list_vms()
    except RuntimeError as e:
        print(f"Failed to list VMs: {e}")
        vms = []
    if not vms:
        print("No VMs found via vultr-cli.")
        vms = manual_hosts()
    if not vms:
        return []

    print("\nplease select one of the following servers:")
    for i, vm in enumerate(vms, 1):
        print(f"  {i}) {vm.id}  {vm.hostname}  {vm.main_ip}")
    print("  all) deploy to every VM")

    answer = input("\n> ").strip()
    if answer.lower() == "all":
        return vms
    if answer.isdigit() and 1 <= int(answer) <= len(vms):
        return [vms[int(answer) - 1]]
    matched = [vm for vm in vms if answer in (vm.id, vm.hostname, vm.main_ip)]
    if not matched:
        print(f"No VM matched '{answer}'")
    return matched


def _choose_apps(cfg: Config) -> list[str]:
    apps = list_apps(cfg)
    if not apps:
        print("No apps found under the configured local bin dir.")
        return []

    print("\nselect app(s) to deploy:")
    for i, app in enumerate(apps, 1):
        print(f"  {i}) {app}")
    print("  all) deploy all apps")

    answer = input("\n> ").strip()
    if answer.lower() == "all":
        return apps
    if answer.isdigit() and 1 <= int(answer) <= len(apps):
        return [apps[int(answer) - 1]]
    matched = [a for a in apps if answer == a or answer in a]
    if not matched:
        print(f"No app matched '{answer}'")
    return matched


def _confirm(plan_lines: list[str]) -> bool:
    print("\n--- deploy plan ---")
    for line in plan_lines:
        print(f"  {line}")
    print("  on any failure: unit auto-rolls back; earlier units of this")
    print("  session roll back too (unless --keep-partial)")
    answer = input("\nProceed? [y/N]: ").strip().lower()
    return answer in ("y", "yes")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="rollout",
        description="Deploy ./bin apps to VMs with automatic rollback.",
    )
    parser.add_argument(
        "--keep-partial",
        action="store_true",
        help="on failure, keep units that already succeeded in this session",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="show what would happen without changing the server",
    )
    parser.add_argument(
        "--yes",
        action="store_true",
        help="skip the confirmation prompt (still rolls back on failure)",
    )
    return parser


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    print("welcome to deployment")

    try:
        cfg = load_or_survey()
    except ConfigError as e:
        print(f"config error: {e}", file=sys.stderr)
        return 2
    except (KeyboardInterrupt, EOFError):
        print("\naborted")
        return 1

    try:
        selected_vms = _choose_vms()
        if not selected_vms:
            return 1
        print(f"you selected: {', '.join(vm.hostname or vm.main_ip for vm in selected_vms)}")

        selected_apps = _choose_apps(cfg)
        if not selected_apps:
            return 1
    except (KeyboardInterrupt, EOFError):
        print("\naborted")
        return 1

    units: list[tuple[Conn, str]] = [
        (conn_from(cfg, vm.main_ip), app) for vm in selected_vms for app in selected_apps
    ]

    if not args.yes:
        plan = [
            f"host(s): {', '.join(vm.main_ip for vm in selected_vms)}",
            f"app(s):  {', '.join(selected_apps)}",
            f"ssh:     {cfg.ssh.user}@<host>:{cfg.ssh.port} key={cfg.ssh.key}",
            f"remote:  {cfg.remote.bin_dir}  backup: {cfg.remote.backup_dir}",
            f"units:   {len(units)}",
        ]
        if args.dry_run:
            plan.append("mode:    DRY RUN (no changes)")
        try:
            if not _confirm(plan):
                print("aborted; nothing was changed")
                return 1
        except (KeyboardInterrupt, EOFError):
            print("\naborted; nothing was changed")
            return 1

    try:
        report = run_session(
            cfg,
            units,
            keep_partial=args.keep_partial,
            dry_run=args.dry_run,
        )
    except KeyboardInterrupt:
        print("\ninterrupted; rollback attempted (see messages above)")
        return 130

    print("\n--- summary ---")
    for outcome in report.outcomes:
        mark = "✓" if outcome.ok else "✗"
        note = outcome.message
        if outcome.rolled_back and not outcome.ok:
            note += " [rolled back]"
        print(f"  {mark} {outcome.app} @ {outcome.host}: {note}")
    if report.session_rolled_back:
        print("  ! session rolled back — server is at pre-session state")
    elif not report.ok:
        print("  ! finished with failures (--keep-partial kept earlier units)")

    return 0 if report.ok else 1


if __name__ == "__main__":
    sys.exit(main())
