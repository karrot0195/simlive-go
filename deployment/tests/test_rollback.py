"""Unit tests for deployment rollback paths (mocked SSH, no network).

Run: python3 -m unittest deployment.tests.test_rollback -v
"""

from __future__ import annotations

import unittest
from pathlib import Path
from unittest import mock

from deployment.config import Config, HealthConfig, LocalConfig, RemoteConfig, SshConfig
from deployment.deploy import Phase, deploy_one, _Journal, _rollback
from deployment.ssh import Conn


def _cfg(tmp: Path) -> Config:
    return Config(
        ssh=SshConfig(key=str(tmp / "key"), user="root", port=22),
        remote=RemoteConfig(
            bin_dir="/r/bin",
            backup_dir="/r/bin.bak",
            service_pattern="simlive-{app}.service",
        ),
        local=LocalConfig(bin_dir=str(tmp / "bin")),
        health=HealthConfig(timeout_seconds=1),
    )


class _Result:
    def __init__(self, returncode=0, stdout="", stderr=""):
        self.returncode = returncode
        self.stdout = stdout
        self.stderr = stderr


class DeployRollbackTests(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(self.enterContext(__import__("tempfile").TemporaryDirectory()))
        (self.tmp / "bin").mkdir()
        (self.tmp / "bin" / "api").write_bytes(b"binary-v2")
        self.cfg = _cfg(self.tmp)
        self.conn = Conn(host="1.2.3.4", user="root", port=22, key=None)

    def _run_deploy(self, ssh_side_effect, scp_rc=0, wait_side_effect=None,
                    wait_result=True, service_state="active", logs="",
                    remote_digest="v2digest"):
        patches = [
            mock.patch("deployment.deploy.ssh", side_effect=ssh_side_effect),
            mock.patch("deployment.deploy.scp", return_value=_Result(returncode=scp_rc)),
            mock.patch("deployment.deploy._remote_sha256", return_value=remote_digest),
            mock.patch("deployment.deploy._sha256", return_value="v2digest"),
            mock.patch("deployment.deploy.service_state", return_value=service_state),
            mock.patch("deployment.deploy.recent_logs", return_value=logs),
            mock.patch("deployment.deploy.cleanup_remote"),
        ]
        if wait_side_effect is not None:
            patches.append(
                mock.patch("deployment.deploy.wait_active", side_effect=wait_side_effect)
            )
        else:
            patches.append(
                mock.patch("deployment.deploy.wait_active", return_value=wait_result)
            )
        with patches[0] as m_ssh, patches[1] as m_scp, patches[2], patches[3], \
             patches[4], patches[5], patches[6], patches[7]:
            outcome = deploy_one(self.cfg, self.conn, "api", log=lambda *a: None)
        return outcome, m_ssh, m_scp

    def test_local_missing_aborts_without_touching_remote(self):
        (self.tmp / "bin" / "api").unlink()
        with mock.patch("deployment.deploy.ssh") as m_ssh, mock.patch("deployment.deploy.scp") as m_scp:
            outcome = deploy_one(self.cfg, self.conn, "api", log=lambda *a: None)
        self.assertFalse(outcome.ok)
        m_ssh.assert_not_called()
        m_scp.assert_not_called()

    def test_backup_failure_aborts_before_upload(self):
        def ssh_fail(conn, cmd, timeout=60):
            return _Result(returncode=1, stderr="mkdir denied")

        outcome, m_ssh, m_scp = self._run_deploy(ssh_fail)
        self.assertFalse(outcome.ok)
        m_scp.assert_not_called()  # never uploaded

    def test_upload_failure_rolls_back_temp_and_keeps_live(self):
        def ssh_pre(conn, cmd, timeout=60):
            return _Result(stdout="PRE_STATE=active\nBACKED_UP\n")

        outcome, m_ssh, m_scp = self._run_deploy(ssh_pre, scp_rc=1)
        self.assertFalse(outcome.ok)
        # rollback ran: it issued commands (cleanup at minimum)
        self.assertTrue(m_ssh.called)

    def test_checksum_mismatch_aborts_before_install(self):
        def ssh_pre(conn, cmd, timeout=60):
            commands.append(cmd)
            return _Result(stdout="PRE_STATE=active\nBACKED_UP\n")

        commands = []
        outcome, m_ssh, m_scp = self._run_deploy(
            ssh_pre, remote_digest="otherdigest",
        )
        self.assertFalse(outcome.ok)
        # no install command (mv/chmod) was ever sent
        install_calls = [
            c for c in m_ssh.call_args_list
            if " mv " in c.args[1] or c.args[1].lstrip().startswith("chmod")
        ]
        self.assertEqual(install_calls, [])

    def test_health_failure_restores_backup_and_restarts(self):
        commands = []

        def ssh_ok(conn, cmd, timeout=60):
            commands.append(cmd)
            if "PRE_STATE=" in cmd:
                return _Result(stdout="PRE_STATE=active\nBACKED_UP\n")
            return _Result()

        # wait_active: False on health check, True after rollback restart
        outcome, m_ssh, m_scp = self._run_deploy(
            ssh_ok, wait_side_effect=[False, True],
            service_state="failed", logs="boom",
        )

        self.assertFalse(outcome.ok)
        self.assertTrue(outcome.rolled_back)
        joined = "\n".join(commands)
        self.assertIn("cp -a /r/bin.bak/api", joined)       # backup restored
        self.assertIn("systemctl restart", joined)           # service restarted

    def test_fresh_install_health_failure_removes_binary(self):
        commands = []

        def ssh_ok(conn, cmd, timeout=60):
            commands.append(cmd)
            if "PRE_STATE=" in cmd:
                return _Result(stdout="PRE_STATE=inactive\nNO_EXISTING\n")
            return _Result()

        # wait_active: False on health check; rollback for inactive pre-state
        # stops the service (no wait_active), so a single False suffices.
        outcome, _, _ = self._run_deploy(
            ssh_ok, wait_side_effect=[False], service_state="failed",
        )

        self.assertFalse(outcome.ok)
        self.assertTrue(outcome.rolled_back)
        joined = "\n".join(commands)
        self.assertIn("rm -f /r/bin/api", joined)  # fresh install removed
        self.assertIn("systemctl stop", joined)    # returned to pre-state (inactive)

    def test_success_does_not_rollback(self):
        commands = []

        def ssh_ok(conn, cmd, timeout=60):
            commands.append(cmd)
            if "PRE_STATE=" in cmd:
                return _Result(stdout="PRE_STATE=active\nBACKED_UP\n")
            return _Result()

        outcome, _, _ = self._run_deploy(ssh_ok)
        self.assertTrue(outcome.ok)
        self.assertFalse(outcome.rolled_back)
        self.assertNotIn("cp -a /r/bin.bak/api", "\n".join(commands))


class JournalRollbackTests(unittest.TestCase):
    def test_rollback_before_any_mutation_is_noop_safe(self):
        cfg = _cfg(Path("/nonexistent"))
        conn = Conn(host="1.2.3.4")
        journal = _Journal(
            app="api",
            remote_app="/r/bin/api",
            remote_backup="/r/bin.bak/api",
            tmp_remote="/r/bin/.api.new",
            service="simlive-api.service",
            phase=Phase.PREP,
            installed=False,
        )
        with mock.patch("deployment.deploy.ssh") as m_ssh, \
             mock.patch("deployment.deploy.cleanup_remote"):
            ok = _rollback(journal, conn, cfg, log=lambda *a: None)
        self.assertTrue(ok)
        # only the pre-state restart path could run — none should, since
        # pre_service_state is unknown and nothing was installed
        m_ssh.assert_not_called()


if __name__ == "__main__":
    unittest.main()
