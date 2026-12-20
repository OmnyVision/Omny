import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

from verify.scenarios import restore_isolation as iso


class NegativeProbeTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.target = Mock(spec=iso.Stack)
        self.target.name = "trial"
        self.volume = "trial_postgres_data"
        self.target.volumes = {self.volume, "trial_logs_pgdata"}
        self.source = Mock()
        self.source.plan.databases = [Mock(volume="source_postgres_data")]
        self.intact = Mock()

    def probe(self, code, owner="trial", cleanup_error=None):
        self.intact.reset_mock()
        empty = {"volume": set(), "container": set(), "network": set()}
        self.target.resources = Mock(side_effect=[empty, dict(empty, volume={self.volume}), empty])
        labels = {
            "com.docker.compose.project": owner,
            "com.docker.compose.volume": "postgres_data",
            "omny.restore.id": "a" * 32,
        }
        result = subprocess.CompletedProcess([], code, stderr="unrelated failure")
        with (
            patch.object(iso, "Stack", return_value=self.target),
            patch.object(iso.subprocess, "run", return_value=result),
            patch.object(iso, "inspect", return_value=[[self.volume, "local", None, labels]]),
            patch.object(iso, "run", side_effect=cleanup_error) as docker,
            self.assertRaisesRegex(RuntimeError, "fixed container_name: expected") as failure,
        ):
            iso.negative_cases(self.folder, self.source, self.folder, self.intact)
        self.assertGreaterEqual(self.target.resources.call_count, 2)
        self.intact.assert_called_once()
        self.assertIn(self.volume, str(getattr(failure.exception, "__notes__", [])))
        return docker, failure.exception

    def test_unexpected_success_and_error_after_first_volume(self):
        for code in (0, 1):
            with self.subTest(code=code):
                docker, _ = self.probe(code)
                docker.assert_called_once_with(
                    ["docker", "volume", "rm", self.volume], "negative probe cleanup"
                )

    def test_unknown_owner_preserved(self):
        docker, _ = self.probe(1, owner="source")
        docker.assert_not_called()

    def test_cleanup_failure_preserves_probe_error(self):
        _, error = self.probe(1, cleanup_error=RuntimeError("cleanup failed"))
        self.assertIn("cleanup failed", str(error.__notes__))

    def test_expected_failure_still_checks_for_leaks(self):
        self.target.resources.side_effect = [
            {"volume": set()},
            {"volume": {self.volume}},
            {"volume": set()},
        ]
        labels = {
            iso.PROJECT: "trial",
            "com.docker.compose.volume": "postgres_data",
            iso.OWNER: "a" * 32,
        }
        with (
            patch.object(iso, "inspect", return_value=[[self.volume, "local", None, labels]]),
            patch.object(iso, "run") as docker,
            self.assertRaisesRegex(RuntimeError, "created resources"),
            iso.negative_probe(self.target, self.intact),
        ):
            pass
        docker.assert_called_once()
        self.intact.assert_called_once()
