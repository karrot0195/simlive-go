"""Remote service state probes and health waits."""

from __future__ import annotations

import time

from .ssh import Conn, ssh


def service_state(conn: Conn, service: str, timeout: int = 30) -> str:
    """Return systemctl is-active output ('active', 'inactive', 'failed', ...)."""
    try:
        result = ssh(conn, f"systemctl is-active {service}", timeout=timeout)
    except Exception:  # noqa: BLE001 — probe failures read as unknown state
        return "unknown"
    state = (result.stdout or "").strip()
    if not state:
        return "unknown" if result.returncode != 0 else "unknown"
    return state.splitlines()[-1].strip()


def wait_active(conn: Conn, service: str, timeout_seconds: int) -> bool:
    """Poll until the service is active, up to timeout_seconds."""
    deadline = time.monotonic() + max(1, timeout_seconds)
    while True:
        if service_state(conn, service) == "active":
            return True
        if time.monotonic() >= deadline:
            return False
        time.sleep(1)


def recent_logs(conn: Conn, service: str, lines: int = 20) -> str:
    """Recent journal lines for a service ('' when unavailable)."""
    try:
        result = ssh(conn, f"journalctl -u {service} -n {lines} --no-pager", timeout=30)
    except Exception:  # noqa: BLE001 — log fetch must never mask the real failure
        return ""
    return (result.stdout or "").strip()
