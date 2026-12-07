# deployment

Safe, rollback-capable rollout of local `bin/` apps to VMs over SSH.

```
python3 deployment/rollout.py             # interactive
python3 deployment/rollout.py --dry-run   # plan only, no changes
python3 deployment/rollout.py --yes       # skip confirmation
python3 -m deployment                     # same as rollout.py
```

## Files

| File | Role |
|---|---|
| `rollout.py` | Thin entry point (original invocation still works). |
| `cli.py` | Interactive menus, confirmation gate, summary. |
| `config.py` | First-run survey → `.personal/deployment.json`; env overrides. |
| `ssh.py` | Local run / ssh / scp helpers (key path comes from config only). |
| `inventory.py` | VM list (vultr-cli, manual fallback) and local app list. |
| `deploy.py` | Single-unit transactional deploy with phase journal + rollback. |
| `batch.py` | Multi-host/session orchestration + session-level rollback. |
| `rollback.py` | Manual restore from on-host backup (`--list`, `--app`). |
| `health.py` | Service state probes, health wait, journal fetch. |
| `tests/test_rollback.py` | Mocked unit tests for every rollback path. |

## First run (survey)

No secrets in code. On first run the survey asks for:

- SSH key path (**required, no default** — validated to exist)
- SSH user / port
- remote bin dir, backup dir, service name pattern
- local bin dir, health timeout

Answers are saved to `.personal/deployment.json` (git-ignored, mode `0600`).
Only the key *path* is stored, never key contents. Re-runs reuse the file;
if the key file later disappears, the survey re-asks just for the key.

Environment overrides (win over the file): `DEPLOY_SSH_KEY`, `DEPLOY_SSH_USER`,
`DEPLOY_SSH_PORT`.

## Rollback plan (every case)

| Case | Remote touched? | Action |
|---|---|---|
| Local source missing | no | abort, no remote command |
| Prep/backup fails | no | abort |
| Upload fails | temp only | delete temp, live binary untouched |
| Checksum mismatch | temp only | delete temp, live binary untouched |
| Install/restart fails | yes | restore backup (or remove fresh install), restore pre-deploy service state |
| Health check fails | yes | same as install failure |
| Ctrl-C mid-deploy | maybe | same as install failure, then exit 130 |
| Later unit fails in a session | earlier units | roll back completed units in reverse order (`--keep-partial` to keep them) |
| Manual | — | `python3 -m deployment.rollback --host H --app A` (pre-`--list`) |

Every unit records pre-deploy service state (`active`/`inactive`) and whether a
backup exists, so rollback returns the host to exactly its pre-session state —
including stopping a service that was not running before.

## Safety rules

- Upload to a hidden temp file, verify SHA-256, then atomic `mv` into place.
- Confirmation gate before any remote change (skip with `--yes`).
- `--dry-run` shows the plan without touching the server.
- Never stores key contents, tokens, or passwords — paths only.
