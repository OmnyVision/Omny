"""Local processes, TCP requests and persistent Agent state."""

import contextlib
import json
import os
import socket
import sqlite3
import subprocess
from pathlib import Path

from verify.harness.project import (
    DEPLOY,
    Project,
    require,
    run,
    until,
)


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def send_record(
    target: int, body: dict, tls=None, *, server_name="omny-server", timeout=5, max_reply=-1
):
    """Send one newline-delimited JSON request and read its acknowledgement."""
    with contextlib.ExitStack() as stack:
        raw = stack.enter_context(socket.create_connection(("127.0.0.1", target), timeout=timeout))
        connection = (
            stack.enter_context(tls.wrap_socket(raw, server_hostname=server_name)) if tls else raw
        )
        connection.sendall(json.dumps(body).encode() + b"\n")
        reply = stack.enter_context(connection.makefile("rb"))
        return json.loads(reply.readline(max_reply))


@contextlib.contextmanager
def process(folder, name, config):
    file = folder / (name + ".yaml")
    file.write_text(json.dumps(config))
    with contextlib.ExitStack() as stack:
        stdout = None
        if name == "proxy" and (folder / "observe.json").exists():
            stdout = stack.enter_context((folder / "proxy-acks").open("ab"))
        child = stack.enter_context(
            subprocess.Popen([folder / ("omny-" + name), "-config", file], stdout=stdout)
        )
        try:
            yield child
        finally:
            if child.poll() is None:
                child.kill()
            child.wait(timeout=10)


def block_log_commit(project, local=False):
    return project.block_writes("vm_logs", logs=not local)


def wait_for_insert(project):
    until(
        lambda: (
            project.logs_sql(
                "SELECT count(*) FROM pg_locks WHERE relation='vm_logs'::regclass AND NOT granted"
            )
            != "0"
        ),
        40,
        interval=0.15,
    )


class AgentFixture:
    """One Agent, its input file and outbox, surviving process restarts."""

    def __init__(
        self, project: Project, folder: Path, source: Path, direct_address=None, *, autonomous=False
    ):
        self.folder = folder
        self.source = source
        source.touch()
        cert = folder / "agent"
        queue = folder / "outbox"
        config = {
            "ServerActive": f"127.0.0.1:{project.port(10051)}",
            "Hostname": "stage1-other",
            "HealthListen": "127.0.0.1:0",
            "ListenPort": free_port(),
            "QueueDir": str(queue),
            "ActiveFormat": "zbxd",
            "TLSConnect": "cert",
            "TLSServerName": "omny-server",
            "TLSCertFile": str(cert / "tls.crt"),
            "TLSKeyFile": str(cert / "tls.key"),
            "TLSCAFile": str(cert / "ca.crt"),
            "Logs": {"Enabled": True, "Sources": [{"Name": "agent", "Path": str(source)}]},
        }

        if direct_address:
            config["Logs"].update(
                Address=direct_address,
                TLS={
                    "mode": "cert",
                    "cert_file": str(cert / "tls.crt"),
                    "key_file": str(cert / "tls.key"),
                    "ca_file": str(cert / "ca.crt"),
                    "server_name": "omny-logs",
                },
            )

        if autonomous:
            config["Logs"]["Autonomous"] = True
        self.config = config
        self.database = queue / "agent.db"

    def start(self):
        return process(self.folder, "agent", self.config)

    def rows(self, table):
        if table not in {"queue", "cursor", "rejected"}:
            raise ValueError(f"Unknown outbox table {table}")
        if not self.database.exists():
            return []
        with contextlib.closing(sqlite3.connect(self.database)) as db:
            if not db.execute("SELECT 1 FROM sqlite_master WHERE name=?", (table,)).fetchone():
                return []
            return db.execute("SELECT * FROM " + table).fetchall()

    def queued_logs(self):
        return {row[1]: row[3] for row in self.rows("queue") if row[2] == "log data"}

    def pending_extended_id(self):
        return next((key for key in self.queued_logs() if key.startswith("ol1:")), None)

    def check_legacy_rollback(self, key):
        folder = self.folder
        agent = self.config
        # Test the released binary on a copy. Its recipient check must stop it
        # before it starts a scheduler, even with the original host and address.
        copy = folder / "rollback"
        copy.mkdir()
        with (
            contextlib.closing(sqlite3.connect(self.database)) as db,
            contextlib.closing(sqlite3.connect(copy / "agent.db")) as target,
        ):
            db.backup(target)
        legacy = dict(agent, QueueDir=str(copy), Logs=dict(agent["Logs"]))
        del legacy["Logs"]["Autonomous"]
        old_config = folder / "legacy.yaml"
        old_config.write_text(json.dumps(legacy))
        old = subprocess.run(
            [folder / "old-agent", "-config", old_config],
            check=False,
            timeout=10,
            capture_output=True,
            text=True,
        )
        require(
            old.returncode and "queue belongs to a different recipient" in old.stdout + old.stderr,
            "v0.2.0 did not reject extended queue",
        )
        with contextlib.closing(sqlite3.connect(copy / "agent.db")) as db:
            require(
                db.execute("SELECT id FROM queue WHERE kind='log data'").fetchone()[0] == key,
                "rollback changed queued log",
            )
        print("v0.2.0 Agent refused extended outbox PASS", flush=True)


def verify_browser(
    origin: str, host: int, password: str, *, other_host="", mode="healthy", timeout=100
) -> None:
    run(
        "node",
        DEPLOY / "verify/scenarios/logs/browser.mjs",
        origin,
        str(host),
        str(other_host),
        mode,
        env=dict(os.environ, STAGE1_PASSWORD=password),
        timeout=timeout,
    )
