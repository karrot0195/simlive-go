"""First-run survey and persisted configuration for deployment.

Secrets policy
--------------
- Nothing secret (and no secret *path*) is hardcoded in source.
- ``ssh.key`` defaults to ``None``. The first run asks the user and stores the
  answer in ``.personal/deployment.json`` (git-ignored, mode 0600).
- Only the *path* of the private key is ever stored — never its contents.
"""

from __future__ import annotations

import json
import os
import sys
from dataclasses import asdict, dataclass, field
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
PERSONAL_DIR = REPO_ROOT / ".personal"
DEFAULT_CONFIG_PATH = PERSONAL_DIR / "deployment.json"

ENV_KEY = "DEPLOY_SSH_KEY"
ENV_USER = "DEPLOY_SSH_USER"
ENV_PORT = "DEPLOY_SSH_PORT"


class ConfigError(RuntimeError):
    """Config missing, invalid, or cannot be created non-interactively."""


@dataclass
class SshConfig:
    key: str | None = None  # path to private key; None until surveyed
    user: str = "root"
    port: int = 22


@dataclass
class RemoteConfig:
    bin_dir: str = "/root/simlive-go/bin"
    backup_dir: str = "/root/simlive-go/bin.bak"
    # systemd unit name pattern; {app} is substituted
    service_pattern: str = "simlive-{app}.service"


@dataclass
class LocalConfig:
    bin_dir: str = "bin"  # repo-relative


@dataclass
class HealthConfig:
    timeout_seconds: int = 15


@dataclass
class Config:
    ssh: SshConfig = field(default_factory=SshConfig)
    remote: RemoteConfig = field(default_factory=RemoteConfig)
    local: LocalConfig = field(default_factory=LocalConfig)
    health: HealthConfig = field(default_factory=HealthConfig)


def _from_dict(data: dict) -> Config:
    ssh = data.get("ssh") or {}
    remote = data.get("remote") or {}
    try:
        port = int(ssh.get("port", 22))
    except (TypeError, ValueError) as e:
        raise ConfigError(f"ssh.port must be an integer, got {ssh.get('port')!r}") from e
    local = data.get("local") or {}
    health = data.get("health") or {}
    try:
        health_timeout = int(health.get("timeout_seconds", 15))
    except (TypeError, ValueError) as e:
        raise ConfigError(
            f"health.timeout_seconds must be an integer, got {health.get('timeout_seconds')!r}"
        ) from e
    return Config(
        ssh=SshConfig(
            key=ssh.get("key") or None,
            user=str(ssh.get("user", "root")),
            port=port,
        ),
        remote=RemoteConfig(
            bin_dir=str(remote.get("bin_dir", RemoteConfig.bin_dir)),
            backup_dir=str(remote.get("backup_dir", RemoteConfig.backup_dir)),
            service_pattern=str(
                remote.get("service_pattern", RemoteConfig.service_pattern)
            ),
        ),
        local=LocalConfig(bin_dir=str(local.get("bin_dir", LocalConfig.bin_dir))),
        health=HealthConfig(timeout_seconds=health_timeout),
    )


def _apply_env(cfg: Config) -> Config:
    """Environment overrides win over the file (never persisted by load)."""
    if ENV_KEY in os.environ:
        cfg.ssh.key = os.environ[ENV_KEY] or None
    if ENV_USER in os.environ:
        cfg.ssh.user = os.environ[ENV_USER]
    if ENV_PORT in os.environ:
        raw = os.environ[ENV_PORT]
        try:
            cfg.ssh.port = int(raw)
        except ValueError as e:
            raise ConfigError(f"{ENV_PORT} must be an integer, got {raw!r}") from e
    return cfg


def load_config(path: Path | None = None) -> Config | None:
    """Load the config file. Returns None when it does not exist yet."""
    path = path or DEFAULT_CONFIG_PATH
    if not path.is_file():
        return None
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as e:
        raise ConfigError(f"config {path} is not valid JSON: {e}") from e
    if not isinstance(data, dict):
        raise ConfigError(f"config {path} must be a JSON object")
    return _apply_env(_from_dict(data))


def save_config(cfg: Config, path: Path | None = None) -> Path:
    path = path or DEFAULT_CONFIG_PATH
    path.parent.mkdir(parents=True, exist_ok=True)
    try:
        path.parent.chmod(0o700)
    except OSError:
        pass
    path.write_text(json.dumps(asdict(cfg), indent=2) + "\n", encoding="utf-8")
    try:
        path.chmod(0o600)
    except OSError:
        pass
    return path


def _ask_key() -> str:
    while True:
        raw = input("SSH private key path (required, no default): ").strip()
        if not raw:
            print("  ! key path is required")
            continue
        key = Path(raw).expanduser()
        if not key.is_file():
            print(f"  ! no such file: {key}")
            continue
        return str(key)


def _ask(prompt: str, default: str | None = None) -> str:
    suffix = f" [{default}]" if default else ""
    answer = input(f"{prompt}{suffix}: ").strip()
    return answer or (default or "")


def survey(path: Path | None = None) -> Config:
    """Interactive first-run survey. Refuses to run non-interactively."""
    path = path or DEFAULT_CONFIG_PATH
    if not sys.stdin.isatty():
        raise ConfigError(
            "no deployment config yet and stdin is not a terminal; "
            f"run once interactively, or create {path}"
        )
    print("First-run deployment survey")
    print(f"  Answers are saved to {path} (git-ignored).")
    print("  Only the key *path* is stored — never key contents.\n")
    while True:
        key = _ask_key()
        user = _ask("SSH user", "root") or "root"
        port_raw = _ask("SSH port", "22") or "22"
        try:
            port = int(port_raw)
        except ValueError:
            print("  ! port must be an integer\n")
            continue
        if not 1 <= port <= 65535:
            print("  ! port must be 1-65535\n")
            continue
        default_bin = f"/{user}/simlive-go/bin"
        bin_dir = _ask("Remote bin dir", default_bin) or default_bin
        backup_dir = _ask("Remote backup dir", f"{bin_dir}.bak") or f"{bin_dir}.bak"
        service = _ask("Service name pattern ({app} = app name)", "simlive-{app}.service")
        local_bin = _ask("Local bin dir (repo-relative)", "bin") or "bin"
        timeout_raw = _ask("Health timeout (seconds)", "15") or "15"
        try:
            timeout = int(timeout_raw)
        except ValueError:
            print("  ! timeout must be an integer\n")
            continue
        cfg = Config(
            ssh=SshConfig(key=key, user=user, port=port),
            remote=RemoteConfig(
                bin_dir=bin_dir,
                backup_dir=backup_dir,
                service_pattern=service,
            ),
            local=LocalConfig(bin_dir=local_bin),
            health=HealthConfig(timeout_seconds=timeout),
        )
        print("\nPlease confirm:")
        print(f"  key:       {cfg.ssh.key}")
        print(f"  user:port: {cfg.ssh.user}@:{cfg.ssh.port}")
        print(f"  bin_dir:   {cfg.remote.bin_dir}")
        print(f"  backup:    {cfg.remote.backup_dir}")
        print(f"  service:   {cfg.remote.service_pattern}")
        print(f"  local:     {cfg.local.bin_dir}")
        print(f"  health:    {cfg.health.timeout_seconds}s")
        if input("Save this configuration? [y/N]: ").strip().lower() in ("y", "yes"):
            saved = save_config(cfg, path)
            print(f"  saved -> {saved}")
            return cfg
        print("  restarting survey\n")


def ensure_ssh_key(cfg: Config, path: Path | None = None) -> Config:
    """Re-ask for the key when it is unset or points at a missing file."""
    path = path or DEFAULT_CONFIG_PATH
    key = cfg.ssh.key
    if key and Path(key).expanduser().is_file():
        return cfg
    if key:
        print(f"Configured SSH key not found: {key}")
    else:
        print("No SSH key configured.")
    if not sys.stdin.isatty():
        raise ConfigError("SSH key missing/unusable and stdin is not a terminal")
    cfg.ssh.key = _ask_key()
    save_config(cfg, path)
    print(f"  saved -> {path}")
    return cfg


def load_or_survey(path: Path | None = None) -> Config:
    path = path or DEFAULT_CONFIG_PATH
    cfg = load_config(path)
    if cfg is None:
        cfg = survey(path)
    return ensure_ssh_key(cfg, path)
