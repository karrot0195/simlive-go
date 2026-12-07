"""Local command, SSH, and SCP helpers.

The SSH key path comes from configuration (``.personal/deployment.json``);
it is never hardcoded here.
"""

from __future__ import annotations

import shlex
import subprocess
from dataclasses import dataclass
from pathlib import Path

from .config import Config

BATCH_OPTS = [
    "-o", "BatchMode=yes",
    "-o", "StrictHostKeyChecking=accept-new",
    "-o", "ConnectTimeout=15",
]


@dataclass(frozen=True)
class Conn:
    host: str
    user: str = "root"
    port: int = 22
    key: Path | None = None

    @property
    def target(self) -> str:
        return f"{self.user}@{self.host}"


def conn_from(cfg: Config, host: str) -> Conn:
    key = Path(cfg.ssh.key).expanduser() if cfg.ssh.key else None
    return Conn(host=host, user=cfg.ssh.user, port=cfg.ssh.port, key=key)


def run(cmd: list[str], timeout: int | None = None) -> subprocess.CompletedProcess:
    """Run a local command (list of args). Returns CompletedProcess."""
    return subprocess.run(
        cmd,
        capture_output=True,
        text=True,
        timeout=timeout,
        check=False,
    )


def ssh(conn: Conn, remote_cmd: str, timeout: int = 60) -> subprocess.CompletedProcess:
    """Run a command on the remote host via ssh."""
    cmd = ["ssh"]
    if conn.key:
        cmd += ["-i", str(conn.key)]
    cmd += ["-p", str(conn.port), *BATCH_OPTS, conn.target, remote_cmd]
    return run(cmd, timeout=timeout)


def scp(
    conn: Conn,
    local: Path,
    remote_path: str,
    timeout: int = 300,
) -> subprocess.CompletedProcess:
    """Upload a local file to an absolute remote path."""
    cmd = ["scp"]
    if conn.key:
        cmd += ["-i", str(conn.key)]
    cmd += ["-P", str(conn.port), *BATCH_OPTS, str(local), f"{conn.target}:{remote_path}"]
    return run(cmd, timeout=timeout)


def q(value: str | Path) -> str:
    """Shell-quote a value for remote commands."""
    return shlex.quote(str(value))


def cleanup_remote(conn: Conn, remote_path: str) -> None:
    """Best-effort removal of a remote temp file. Never raises."""
    try:
        ssh(conn, f"rm -f {q(remote_path)}", timeout=30)
    except Exception:  # noqa: BLE001 — cleanup must not mask the real error
        pass
