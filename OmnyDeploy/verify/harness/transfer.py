"""Migration and rollback commands for a disposable database pair."""

import contextlib
import os
import subprocess

from verify.harness.project import ROOT, require, run


class TransferTool:
    """Run transfer commands against a fixed pair of databases."""

    def __init__(self, project, folder):
        self.project = project
        self.cmd = folder / "transfer"
        run("go", "build", "-o", self.cmd, "./cmd/omny-logs-transfer", cwd=ROOT / "OmnyLogs")
        self.env = dict(
            os.environ,
            LOGS_TRANSFER_SOURCE=project.dsn(logs=False),
            LOGS_TRANSFER_DESTINATION=project.dsn(logs=True),
        )

    def run(self, *args, expected=0, error=None):
        r = subprocess.run(
            [self.cmd, *args], check=False, env=self.env, capture_output=True, text=True, timeout=60
        )
        if error is not None:
            require(r.returncode != 0 and error in r.stderr, f"{args[0]}: expected {error}")
            return r.stdout
        require(r.returncode == expected, f"{args[0]} returned {r.returncode}: {r.stderr}")
        if expected:
            print(r.stderr.strip(), flush=True)
        return r.stdout

    @contextlib.contextmanager
    def snapshot(self):
        with subprocess.Popen(
            [self.cmd, "snapshot"], env=self.env, stdout=subprocess.PIPE, text=True
        ) as proc:
            try:
                token = proc.stdout.readline().strip()
                require(token, "empty snapshot token")
                yield token
            finally:
                proc.terminate()

    def pause(self):
        project = self.project
        project.sql(
            "UPDATE logs_route SET mode='paused',hold_host_deletes=true,retention_enabled=false"
        )
        project.logs_sql("UPDATE logs_transfer_gate SET paused=true,retention_enabled=false")
