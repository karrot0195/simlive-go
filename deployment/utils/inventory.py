"""Discovery of deploy targets (VMs) and local apps."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path

from .config import Config, REPO_ROOT
from .ssh import run


@dataclass(frozen=True)
class Vm:
    id: str
    hostname: str
    main_ip: str


def list_vms() -> list[Vm]:
    """List VMs via vultr-cli. Raises RuntimeError when unavailable."""
    result = run(["vultr-cli", "instance", "list", "-o", "json"], timeout=60)
    if result.returncode != 0:
        raise RuntimeError(
            f"vultr-cli failed: {result.stderr.strip() or result.stdout.strip() or 'unknown error'}"
        )
    import json

    try:
        data = json.loads(result.stdout)
    except json.JSONDecodeError as e:
        raise RuntimeError(f"vultr-cli returned invalid JSON: {e}") from e
    vms = []
    for item in data.get("instances", []):
        vms.append(
            Vm(
                id=str(item.get("id", "")),
                hostname=str(item.get("hostname", "")),
                main_ip=str(item.get("main_ip", "")),
            )
        )
    return vms


def manual_hosts() -> list[Vm]:
    """Fallback when vultr-cli is unavailable: ask for hosts directly."""
    raw = input("vultr-cli unavailable. Enter host(s), comma-separated: ").strip()
    hosts = [h.strip() for h in raw.split(",") if h.strip()]
    return [Vm(id=h, hostname=h, main_ip=h) for h in hosts]


def list_apps(cfg: Config) -> list[str]:
    """App names from the configured local bin dir (files only)."""
    bin_dir = Path(cfg.local.bin_dir)
    if not bin_dir.is_absolute():
        bin_dir = REPO_ROOT / bin_dir
    if not bin_dir.is_dir():
        return []
    return sorted(p.name for p in bin_dir.iterdir() if p.is_file())
