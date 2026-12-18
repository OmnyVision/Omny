"""Contracts for the disposable stand, independent of Docker and Go."""

import json
import os
import subprocess
import unittest
from unittest.mock import Mock, call, patch
from urllib.error import URLError

from verify.harness import catalogue
from verify.harness.fixtures import AUTONOMY_HOSTS, NEW_HOST, LogServer
from verify.harness.gotest import LogsTests
from verify.harness.project import Project, workspace
from verify.scenarios.logs.transfer import AdapterClient


class ServerFixtureTest(unittest.TestCase):
    def test_autonomous_policy_replacement_preserves_routes(self):
        identities = {"agent": "A", "replacement": "B", "proxy": "P", "omny-logs": "L"}
        with workspace() as folder:
            for epoch, name in enumerate(("agent", "replacement"), start=1):
                LogServer(
                    identities,
                    agent=name,
                    hosts=AUTONOMY_HOSTS,
                    agent_address="127.0.0.1:12345",
                    separate=True,
                    epoch=epoch,
                ).write(folder)
                config = (folder / "server.yaml").read_text()
                self.assertIn(f'  "{identities[name]}": [{", ".join(AUTONOMY_HOSTS)}]', config)
                self.assertIn(f'  {NEW_HOST}: "127.0.0.1:12345"', config)
                self.assertIn(f"logs_access_epoch: {epoch}", config)
                self.assertIn('  "P": [stage1-main, stage1-other]', config)
            self.assertNotIn('  "A":', config)

    def test_revoking_proxy_removes_both_binding_and_grants(self):
        identities = {"agent": "A", "proxy": "P", "proxy-q": "Q", "omny-logs": "L"}
        with workspace() as folder:
            LogServer(identities, proxy=False, second_proxy=True, epoch=4).write(folder)
            config = (folder / "server.yaml").read_text()
            self.assertNotIn('  "P":', config)
            self.assertEqual(config.count('  "Q":'), 2)


class WorkspaceTest(unittest.TestCase):
    def test_restores_environment_and_removes_files_after_failure(self):
        with patch.dict(os.environ, {"JWT_SECRET": "original"}):
            os.environ.pop("STAGE2_CERTS", None)
            with self.assertRaisesRegex(RuntimeError, "scenario failed"), workspace() as folder:
                os.environ["STAGE2_CERTS"] = str(folder)
                del os.environ["JWT_SECRET"]
                (folder / "config").touch()
                raise RuntimeError("scenario failed")
            self.assertFalse(folder.exists())
            self.assertEqual(os.environ["JWT_SECRET"], "original")
            self.assertNotIn("STAGE2_CERTS", os.environ)


class ProjectTest(unittest.TestCase):
    def setUp(self):
        folder = self.enterContext(workspace())
        self.project = Project("fixture", folder, {"services": {}})

    def test_reconfigure_keeps_compose_identity(self):
        config = {"services": {"logs": {"image": "upgrade"}}}
        command = self.project.command.copy()
        self.project.configure(config)
        self.assertEqual(self.project.command, command)
        self.assertEqual(json.loads(self.project.file.read_text()), config)

    def test_reports_cleanup_failure_without_masking_original_error(self):
        with (
            patch.object(self.project, "compose", side_effect=OSError("cleanup")) as compose,
            self.assertRaisesRegex(ValueError, "scenario") as caught,
            self.project,
        ):
            raise ValueError("scenario")
        compose.assert_called_once_with("down", "-v", "--remove-orphans")
        self.assertIn("cleanup", caught.exception.__notes__[0])

    def test_cleanup_error_fails_successful_scenario(self):
        with (
            patch.object(self.project, "compose", side_effect=OSError("cleanup")),
            self.assertRaisesRegex(OSError, "cleanup"),
            self.project,
        ):
            pass

    @patch("verify.harness.project.output", side_effect=["127.0.0.1:10101", "127.0.0.1:20202"])
    def test_restart_refreshes_endpoint(self, output):
        self.assertEqual(self.project.url("omny-logs", 8080), "http://127.0.0.1:10101")
        self.assertEqual(self.project.url("omny-logs", 8080), "http://127.0.0.1:20202")
        output.assert_called_with(*self.project.command, "port", "omny-logs", "8080")

    @patch("verify.harness.project.output")
    def test_database_routing(self, output):
        for query, service, user, database in [
            (self.project.sql, "postgres", "omny", "omny"),
            (self.project.logs_sql, "postgres-logs", "postgres", "omny_logs"),
        ]:
            with self.subTest(service=service):
                query("SELECT 1")
                args = output.call_args.args
                self.assertEqual(args[args.index("exec") + 2], service)
                self.assertEqual(args[args.index("-U") + 1], user)
                self.assertEqual(args[args.index("-d") + 1], database)


class AdapterClientTest(unittest.TestCase):
    def setUp(self):
        with patch("verify.scenarios.logs.transfer.ssl.create_default_context"):
            self.client = AdapterClient(Mock(), self.enterContext(workspace()))
        self.row = {"sample_id": "fixture", "clock": 7}
        self.retry = {
            "batch_id": "fixture",
            "results": [{"sample_id": "fixture", "status": "retry", "reason": "logs_unavailable"}],
        }

    @patch("verify.harness.project.time.sleep")
    def test_reconnect_resends_identical_record(self, _sleep):
        stored = {"batch_id": "fixture", "results": [{"sample_id": "fixture", "status": "stored"}]}
        with patch.object(self.client, "submit", side_effect=[self.retry, stored]) as submit:
            self.client.send_after_restart("log data", self.row)
        self.assertEqual(submit.call_args_list, [call("log data", self.row)] * 2)

    def test_transfer_requires_immediate_ack(self):
        with (
            patch.object(self.client, "submit", return_value=self.retry),
            self.assertRaisesRegex(RuntimeError, "logs_unavailable"),
        ):
            self.client.send("log data", self.row)

    def test_reconnect_rejects_unrelated_retry(self):
        ack = dict(self.retry, batch_id="unrelated")
        with (
            patch.object(self.client, "submit", return_value=ack),
            self.assertRaisesRegex(RuntimeError, "unrelated"),
        ):
            self.client.send_after_restart("log data", self.row)


class StartupTest(unittest.TestCase):
    def setUp(self):
        self.request = self.enterContext(patch.object(catalogue, "request"))
        self.enterContext(patch.object(catalogue.time, "sleep"))

    def test_waits_for_http_metrics_and_readiness(self):
        state = {"trusted": True, "remaining_ms": 8000}
        metrics = (200, {"ingest": {"snapshot": {"lease": state, "restored": 1}}})
        self.request.side_effect = [
            URLError("starting"),
            (200, {}),
            (200, {"ingest": {}}),
            (200, {}),
            metrics,
            (503, {}),
            (200, {}),
            metrics,
            (200, {}),
        ]
        self.assertEqual(catalogue.wait_for_lease("receiver", previous_ms=9000), state)

    def test_deadline_includes_last_response(self):
        self.request.return_value = (503, {})
        with (
            patch.object(catalogue.time, "monotonic", side_effect=[0, 0, 0, 1, 1]),
            self.assertRaisesRegex(TimeoutError, "healthz=503"),
        ):
            catalogue.wait_for_lease("receiver", timeout=1)

    def test_bad_json_is_fatal(self):
        self.request.side_effect = json.JSONDecodeError("broken", "", 0)
        with self.assertRaises(json.JSONDecodeError):
            catalogue.wait_for_lease("receiver")

    def test_restore_failure_and_extended_lease_are_fatal(self):
        for ingest in [{"restore_unavailable": 1}, {"snapshot": {"lease": {"remaining_ms": 9000}}}]:
            self.request.side_effect = [(200, {}), (200, {"ingest": ingest})]
            with self.assertRaises(RuntimeError):
                catalogue.wait_for_lease("receiver", previous_ms=9000)


class GoSelectionTest(unittest.TestCase):
    @patch("builtins.print")
    @patch("verify.harness.gotest.subprocess.run")
    def test_zero_exit_is_insufficient_without_one_pass_per_case(self, run, _print):
        passed = "--- PASS: TestDelivery (0.01s)\n"
        suite = LogsTests({})
        for invoke in (
            lambda: suite.run("./verify", "TestDelivery"),
            lambda: suite.run_binary("verify", "TestDelivery"),
        ):
            for stdout in (
                "PASS\n",
                passed * 2,
                passed + "--- SKIP: TestDelivery/network (0.00s)\n",
                passed + "--- FAIL: TestDelivery\n",
            ):
                with self.subTest(stdout=stdout):
                    run.return_value = subprocess.CompletedProcess([], 0, stdout)
                    with self.assertRaises(RuntimeError):
                        invoke()
            run.return_value = subprocess.CompletedProcess([], 1, passed)
            with self.assertRaises(subprocess.CalledProcessError):
                invoke()
            run.return_value = subprocess.CompletedProcess([], 0, passed)
            self.assertEqual(invoke(), passed)


if __name__ == "__main__":
    unittest.main()
