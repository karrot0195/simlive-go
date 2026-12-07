"""Transactional deploy of one app to one VM, with rollback for every failure case.

Failure cases and their rollback plan
-------------------------------------
===========================  =====================================================
Case                         Rollback action
===========================  =====================================================
Local source missing         abort before touching the remote
Remote prep/backup fails     abort; remote binary untouched
Upload fails                 abort; delete temp upload; remote binary untouched
Checksum mismatch            abort; delete temp upload; remote binary untouched
Install/restart fails        restore backup (or delete fresh install), restart,
                             restore pre-deploy service state
Health check fails           same as install/restart failure
KeyboardInterrupt mid-deploy same as install/restart failure (best effort)
===========================  =====================================================
"""

from __future__ import annotations

import hashlib
from dataclasses import dataclass, field
from enum import Enum
from pathlib import Path

from .config import Config, REPO_ROOT
from .health import recent_logs, service_state, wait_active
from .ssh import Conn, cleanup_remote, q, scp, ssh


class Phase(str, Enum):
    PREP = "prep"
    UPLOAD = "upload"
    VERIFY = "verify"
    INSTALL = "install"
    HEALTH = "health"


@dataclass
class DeployOutcome:
    ok: bool
    app: str
    host: str
    message: str
    rolled_back: bool = False
    # remote state before the deploy, needed to restore it on rollback
    pre_service_state: str = "unknown"
    had_backup: bool = False


@dataclass
class _Journal:
    """Tracks which remote mutations have happened so rollback knows where to stop."""

    app: str
    remote_app: str
    remote_backup: str
    tmp_remote: str
    service: str
    phase: Phase = Phase.PREP
    had_backup: bool = False
    pre_service_state: str = "unknown"
    installed: bool = False  # live binary replaced
    steps_done: list[str] = field(default_factory=list)


def _sha256(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def _remote_sha256(conn: Conn, remote_path: str) -> str | None:
    try:
        result = ssh(conn, f"sha256sum {q(remote_path)}", timeout=60)
    except Exception:  # noqa: BLE001 — verify must degrade to "unknown"
        return None
    if result.returncode != 0:
        return None
    parts = (result.stdout or "").strip().split()
    return parts[0] if parts else None


def _rollback(journal: _Journal, conn: Conn, cfg: Config, log=print) -> bool:
    """Restore the remote to its pre-deploy state. Returns True when confirmed safe.

    Always safe to call: if nothing was mutated yet it only removes the temp file.
    """
    log("  <- rolling back")

    # 1. Always drop the temp upload if present (harmless if already gone).
    cleanup_remote(conn, journal.tmp_remote)

    # 2. Restore the live binary only if we replaced it.
    if journal.installed:
        if journal.had_backup:
            restore = ssh(
                conn,
                f"cp -a {q(journal.remote_backup)} {q(journal.remote_app)}",
                timeout=60,
            )
            if restore.returncode != 0:
                log(
                    f"  ! rollback FAILED: cannot restore backup "
                    f"({restore.stderr.strip()}); manual intervention needed"
                )
                return False
        else:
            # Fresh install: there was no previous binary — remove the broken one.
            remove = ssh(conn, f"rm -f {q(journal.remote_app)}", timeout=30)
            if remove.returncode != 0:
                log(
                    f"  ! rollback FAILED: cannot remove fresh install "
                    f"({remove.stderr.strip()}); manual intervention needed"
                )
                return False

    # 3. Restore the pre-deploy service state — only needed if we replaced
    #    the binary (otherwise the service is already in its pre-deploy state).
    if journal.installed and journal.pre_service_state == "active":
        restart = ssh(conn, f"systemctl restart {q(journal.service)}", timeout=60)
        if restart.returncode != 0:
            log(
                f"  ! rollback FAILED: cannot restart {journal.service} "
                f"({restart.stderr.strip()}); manual intervention needed"
            )
            return False
        if not wait_active(conn, journal.service, cfg.health.timeout_seconds):
            log(
                f"  ! rollback FAILED: {journal.service} not active after restore; "
                "manual intervention needed"
            )
            return False
    elif journal.installed and journal.pre_service_state != "active":
        # We started a service that was not running before — stop it again.
        ssh(conn, f"systemctl stop {q(journal.service)} || true", timeout=30)

    if journal.installed and journal.had_backup:
        log("  <- rollback OK — previous binary restored, service state restored")
    elif journal.installed:
        log("  <- rollback OK — fresh install removed, service state restored")
    else:
        log("  <- rollback OK — remote was not modified")
    return True


def deploy_one(
    cfg: Config,
    conn: Conn,
    app: str,
    log=print,
    dry_run: bool = False,
) -> DeployOutcome:
    """Deploy a single app to a single host. Every failure rolls the remote back."""
    log(f"\n[deploy] host={conn.host} app={app}")

    service = cfg.remote.service_pattern.format(app=app)
    remote_app = f"{cfg.remote.bin_dir}/{app}"
    remote_backup = f"{cfg.remote.backup_dir}/{app}"
    tmp_remote = f"{cfg.remote.bin_dir}/.{app}.new"

    journal = _Journal(
        app=app,
        remote_app=remote_app,
        remote_backup=remote_backup,
        tmp_remote=tmp_remote,
        service=service,
    )

    def fail(phase: Phase, message: str, do_rollback: bool = True) -> DeployOutcome:
        log(f"  ! {phase.value} failed: {message}")
        rolled_back = False
        if do_rollback:
            rolled_back = _rollback(journal, conn, cfg, log=log)
        return DeployOutcome(
            ok=False,
            app=app,
            host=conn.host,
            message=message,
            rolled_back=rolled_back,
            pre_service_state=journal.pre_service_state,
            had_backup=journal.had_backup,
        )

    # ---- Phase: local source ----
    local_app = Path(cfg.local.bin_dir)
    if not local_app.is_absolute():
        local_app = REPO_ROOT / local_app
    local_app = local_app / app
    if not local_app.is_file():
        # Nothing remote has been touched — no rollback needed.
        log(f"  ! local file not found: {local_app}")
        return DeployOutcome(
            ok=False,
            app=app,
            host=conn.host,
            message=f"local file not found: {local_app}",
        )

    if dry_run:
        log("  [dry-run] would deploy:")
        log(f"    local:  {local_app}")
        log(f"    remote: {remote_app} (service {service})")
        log(f"    backup: {remote_backup}")
        return DeployOutcome(ok=True, app=app, host=conn.host, message="dry-run")

    # ---- Phase: prep (capture pre-state + backup) ----
    journal.phase = Phase.PREP
    try:
        prep = ssh(
            conn,
            f"mkdir -p {q(cfg.remote.bin_dir)} {q(cfg.remote.backup_dir)} && "
            f"STATE=$(systemctl is-active {q(service)} 2>/dev/null || true); "
            f"STATE=${{STATE:-unknown}}; "
            f"echo \"PRE_STATE=$STATE\"; "
            f"if [ -f {q(remote_app)} ]; then "
            f"  cp -a {q(remote_app)} {q(remote_backup)} && echo BACKED_UP; "
            f"else "
            f"  echo NO_EXISTING; "
            f"fi",
            timeout=60,
        )
    except Exception as e:  # noqa: BLE001 — SSH timeouts etc.
        return fail(Phase.PREP, f"ssh error: {e}", do_rollback=True)

    if prep.returncode != 0:
        return fail(Phase.PREP, prep.stderr.strip() or "prep command failed")

    for line in prep.stdout.splitlines():
        if line.startswith("PRE_STATE="):
            journal.pre_service_state = line.split("=", 1)[1].strip() or "unknown"
    journal.had_backup = "BACKED_UP" in prep.stdout
    log(
        f"  -> pre-state: service={journal.pre_service_state} "
        f"backup={'saved' if journal.had_backup else 'none (fresh install)'}"
    )

    # ---- Phase: upload to temp ----
    journal.phase = Phase.UPLOAD
    try:
        scp_result = scp(conn, local_app, tmp_remote, timeout=300)
    except Exception as e:  # noqa: BLE001 — scp timeouts
        return fail(Phase.UPLOAD, f"scp error: {e}")
    if scp_result.returncode != 0:
        return fail(Phase.UPLOAD, scp_result.stderr.strip() or "scp failed")
    log("  -> uploaded to temp file")

    # ---- Phase: verify checksum before touching the live binary ----
    journal.phase = Phase.VERIFY
    local_digest = _sha256(local_app)
    remote_digest = _remote_sha256(conn, tmp_remote)
    if remote_digest is None:
        return fail(Phase.VERIFY, "could not read remote checksum")
    if remote_digest != local_digest:
        return fail(
            Phase.VERIFY,
            f"checksum mismatch (local={local_digest[:12]} remote={remote_digest[:12]})",
        )
    log(f"  -> checksum verified ({local_digest[:12]})")

    # ---- Phase: install (atomic mv into place) + restart ----
    journal.phase = Phase.INSTALL
    journal.installed = True  # from the mv onward we may have replaced the binary
    try:
        install = ssh(
            conn,
            f"chmod +x {q(tmp_remote)} && "
            f"mv {q(tmp_remote)} {q(remote_app)} && "
            f"systemctl restart {q(service)}",
            timeout=60,
        )
    except KeyboardInterrupt:
        log("  ! interrupted during install")
        _rollback(journal, conn, cfg, log=log)
        raise
    except Exception as e:  # noqa: BLE001
        return fail(Phase.INSTALL, f"ssh error: {e}")
    if install.returncode != 0:
        return fail(Phase.INSTALL, install.stderr.strip() or "install/restart failed")
    log("  -> installed and restarted")

    # ---- Phase: health ----
    journal.phase = Phase.HEALTH
    try:
        healthy = wait_active(conn, service, cfg.health.timeout_seconds)
    except KeyboardInterrupt:
        log("  ! interrupted during health check")
        _rollback(journal, conn, cfg, log=log)
        raise
    if not healthy:
        state = service_state(conn, service)
        logs = recent_logs(conn, service)
        if logs:
            log("  --- recent logs ---")
            for line in logs.splitlines():
                log(f"    {line}")
            log("  -------------------")
        return fail(Phase.HEALTH, f"service not active (state={state})")

    log(f"  ✓ deployed {app} to {conn.host} — service active")
    return DeployOutcome(
        ok=True,
        app=app,
        host=conn.host,
        message="deployed; service active",
        pre_service_state=journal.pre_service_state,
        had_backup=journal.had_backup,
    )
