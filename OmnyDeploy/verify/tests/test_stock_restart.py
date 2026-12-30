import os
import subprocess
from pathlib import Path
from unittest import TestCase
from unittest.mock import Mock, patch

from verify.scenarios.logs import autonomy


class StockRestartTests(TestCase):
    def setUp(self):
        project = Mock(name="project", command=["test"])
        project.name = "isolated"
        self.scenario = autonomy.AutonomyScenario(project, None, "", {})
        self.scenario.logs = Mock()
        self.scenario.logs.page.return_value = (200, {})
        self.enterContext(
            patch.dict(os.environ, STAND_SERVER_IMAGE="server", STAND_LOGS_IMAGE="logs")
        )
        for name, value in (
            ("lease", {"remaining_ms": 54000}),
            ("wait_for_lease", {"remaining_ms": 50000}),
            ("metrics", {"snapshot": {"restored": 1}}),
            ("output", ""),
        ):
            self.enterContext(patch.object(autonomy, name, return_value=value))
        self.run_cmd = self.enterContext(patch.object(autonomy, "run"))
        self.run_cmd.return_value.stdout = "cid"
        autonomy.output.side_effect = [
            "",
            '[{"Type":"volume","Destination":"/state","Name":"proof"},{"Type":"volume","Destination":"/var/lib/postgresql/data","Name":"pg"}]',
            "proof",
        ]

    def check_calls(self):
        up, ps, rm = self.run_cmd.call_args_list
        prefix = ["docker", "compose", "-p", "isolated"]
        for suffix in ("", ".logs", ".logs-ingest", ".logs-autonomy"):
            prefix.extend(["-f", autonomy.DEPLOY / f"docker-compose{suffix}.yml"])
        self.assertEqual(up.args, (*prefix, "up", "-d", "--wait", "--no-build", "omny-logs"))
        self.assertEqual(ps.args, (*prefix, "ps", "-aq", "logs-state-init"))
        self.assertEqual(rm.args, (*prefix, "rm", "-sfv", "logs-state-init"))
        self.assertIs(up.kwargs["env"], rm.kwargs["env"])
        self.assertIs(up.kwargs["env"], ps.kwargs["env"])
        self.assertEqual(up.kwargs["env"]["OMNY_LOGS_IMAGE"], "logs")
        self.assertEqual(up.kwargs["env"]["OMNY_SERVER_IMAGE"], "server")

    @patch.object(autonomy, "logs_port", side_effect=[21001, 21002])
    @patch.object(autonomy, "LogServer")
    def test_monitoring_retained_without_bypassing_relay(self, _server, _port):
        services = {
            "omny-server": {
                "networks": {"default": None, "monitoring": None},
                "healthcheck": {},
                "ports": [],
            },
            "postgres-logs": {},
            "logs-migrate": {},
        }
        for name in ("omny-logs", "logs-secondary"):
            services[name] = {
                "networks": {"default": None, "monitoring": None},
                "depends_on": {"omny-server": {}},
                "environment": {},
                "healthcheck": {"test": ["ready"]},
                "volumes": [],
            }
        model = {"services": services, "networks": {"monitoring": {}}, "volumes": {}}
        autonomy.configure_network(model, "isolated", Path("test"))
        server = services["omny-server"]["networks"]
        self.assertIn("monitoring", server)
        for name in ("omny-logs", "logs-secondary"):
            networks = set(services[name]["networks"])
            self.assertTrue(networks.isdisjoint(server))
            self.assertEqual(networks.intersection(services["relay"]["networks"]), {"control"})

    def test_partial_start(self):
        self.run_cmd.side_effect = [subprocess.TimeoutExpired("up", 1), Mock(stdout=""), None]
        with self.assertRaises(subprocess.TimeoutExpired):
            self.scenario.verify_stock_restart()
        self.check_calls()

    def test_check_interrupted(self):
        self.run_cmd.return_value.stdout = ""
        self.scenario.logs.page.side_effect = KeyboardInterrupt
        with self.assertRaises(KeyboardInterrupt):
            self.scenario.verify_stock_restart()
        self.check_calls()

    def test_cleanup_failed(self):
        self.run_cmd.side_effect = [None, Mock(stdout=""), OSError("cleanup")]
        with self.assertRaisesRegex(OSError, "cleanup"):
            self.scenario.verify_stock_restart()
        self.check_calls()

    def test_preserve_failure(self):
        failure = subprocess.CalledProcessError(1, "up")
        self.run_cmd.side_effect = [failure, Mock(stdout=""), OSError("cleanup")]
        with self.assertRaises(subprocess.CalledProcessError) as caught:
            self.scenario.verify_stock_restart()
        self.assertIs(caught.exception, failure)
        self.assertIn("cleanup", failure.__notes__[0])
        self.check_calls()

    def test_success(self):
        self.scenario.verify_stock_restart()
        self.check_calls()

    def test_leak(self):
        autonomy.output.side_effect = [
            "",
            '[{"Type":"volume","Destination":"/state","Name":"proof"},{"Type":"volume","Destination":"/var/lib/postgresql/data","Name":"pg"}]',
            "proof\npg",
        ]
        with self.assertRaisesRegex(RuntimeError, "volume leaked"):
            self.scenario.verify_stock_restart()
        self.check_calls()
