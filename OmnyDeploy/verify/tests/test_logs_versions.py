import unittest
from unittest.mock import Mock

from verify.harness.project import workspace
from verify.scenarios.logs.versions import verify_server_upgrade


class ServerUpgradeTest(unittest.TestCase):
    def test_latest_migration_tracks_new_files(self):
        project = Mock()
        with workspace() as migrations:
            (migrations / "00001_initial.up.sql").touch()
            (migrations / "00003_rollback.down.sql").touch()
            (migrations / "00004_directory.up.sql").mkdir()
            project.sql.return_value = "00001_initial"
            verify_server_upgrade(project, migrations)

            (migrations / "00002_next.up.sql").touch()
            with self.assertRaisesRegex(RuntimeError, "expected 00002_next, found '00001_initial'"):
                verify_server_upgrade(project, migrations)
            project.sql.return_value = "00002_next"
            verify_server_upgrade(project, migrations)

    def test_missing_migrations_fail_before_query(self):
        project = Mock()
        with workspace() as migrations:
            with self.assertRaisesRegex(RuntimeError, "No server migrations"):
                verify_server_upgrade(project, migrations)
        project.sql.assert_not_called()
