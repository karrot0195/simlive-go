"""Multi-host / multi-app deploy orchestration with session rollback.

Session rollback plan: if any unit fails after earlier units in the same
session already succeeded, those completed units are rolled back in reverse
order (unless keep_partial=True), so a batch either fully lands or fully
reverts to the pre-session state.
"""

from __future__ import annotations

from dataclasses import dataclass, field

from .config import Config
from .deploy import DeployOutcome, deploy_one
from .ssh import Conn, conn_from, q, ssh
from .health import wait_active


@dataclass
class SessionReport:
    outcomes: list[DeployOutcome] = field(default_factory=list)
    session_rolled_back: bool = False

    @property
    def ok(self) -> bool:
        return all(o.ok for o in self.outcomes) and not self.session_rolled_back


def rollback_completed(
    cfg: Config,
    completed: list[DeployOutcome],
    log=print,
) -> bool:
    """Roll back already-completed units of this session, newest first."""
    all_ok = True
    for outcome in reversed(completed):
        log(f"\n[session-rollback] {outcome.app} @ {outcome.host}")
        conn = conn_from(cfg, outcome.host)
        ok = _rollback_one(cfg, conn, outcome, log=log)
        if not ok:
            all_ok = False
    return all_ok


def _rollback_one(
    cfg: Config,
    conn: Conn,
    outcome: DeployOutcome,
    log=print,
) -> bool:
    service = cfg.remote.service_pattern.format(app=outcome.app)
    remote_app = f"{cfg.remote.bin_dir}/{outcome.app}"
    remote_backup = f"{cfg.remote.backup_dir}/{outcome.app}"

    if outcome.had_backup:
        restore = ssh(
            conn,
            f"cp -a {q(remote_backup)} {q(remote_app)} && "
            f"systemctl restart {q(service)}",
            timeout=60,
        )
        if restore.returncode != 0:
            log(f"  ! restore failed: {restore.stderr.strip()}")
            return False
        if not wait_active(conn, service, cfg.health.timeout_seconds):
            log(f"  ! {service} not active after restore")
            return False
        log("  <- restored previous binary, service active")
        return True

    # Fresh install: remove binary and return service to its pre-session state.
    remove = ssh(
        conn,
        f"rm -f {q(remote_app)} && systemctl stop {q(service)} || true",
        timeout=60,
    )
    if remove.returncode != 0:
        log(f"  ! cleanup failed: {remove.stderr.strip()}")
        return False
    log("  <- fresh install removed, service stopped")
    return True


def run_session(
    cfg: Config,
    units: list[tuple[Conn, str]],
    log=print,
    keep_partial: bool = False,
    dry_run: bool = False,
) -> SessionReport:
    """Deploy each (conn, app) unit. On first failure: session rollback.

    units: ordered list of (connection, app) pairs to deploy.
    keep_partial: when True, leave earlier successful units deployed on failure.
    """
    report = SessionReport()
    completed: list[DeployOutcome] = []

    for conn, app in units:
        try:
            outcome = deploy_one(cfg, conn, app, log=log, dry_run=dry_run)
        except KeyboardInterrupt:
            log("\n[interrupted] rolling back in-flight and completed units")
            # deploy_one rolls back its own remote on the way out only for
            # handled failures; an interrupt during it is caught inside via
            # finally-style handling in deploy phases — here we still roll
            # back whatever this session completed.
            if completed and not keep_partial:
                report.session_rolled_back = rollback_completed(cfg, completed, log=log)
            report.outcomes.append(
                DeployOutcome(
                    ok=False,
                    app=app,
                    host=conn.host,
                    message="interrupted",
                    rolled_back=report.session_rolled_back,
                )
            )
            return report
        report.outcomes.append(outcome)
        if outcome.ok:
            completed.append(outcome)
            continue

        # Failure: deploy_one already rolled back its own unit.
        if completed and not keep_partial:
            log("\n[session] a unit failed — rolling back completed units of this session")
            report.session_rolled_back = rollback_completed(cfg, completed, log=log)
        elif completed:
            log("\n[session] a unit failed — keeping completed units (--keep-partial)")
        return report

    return report
