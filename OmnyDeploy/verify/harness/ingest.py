"""Network ingest setup and recovery at the two database commit boundaries."""

import json
import os
import secrets
import socket
import ssl
import time
from dataclasses import dataclass, field
from pathlib import Path

from verify.harness.project import Project, require, until


def process_crash(project, folder, after_claim):
    # Hold the database operation at a known boundary. TCP closes without an ACK
    # when the receiver dies. On restart the sender reuses the original ID.
    record = "kill-after-claim" if after_claim else "kill-before-claim"
    table = "vm_logs" if after_claim else "sample_owners"
    tls = ssl.create_default_context(cafile=str(folder / "agent/ca.crt"))
    tls.load_cert_chain(folder / "agent/tls.crt", folder / "agent/tls.key")
    body = (
        json.dumps(
            {
                "request": "log data",
                "host": "stage1-main",
                "batch_id": record,
                "data": [{"sample_id": record, "message": record, "clock": int(time.time())}],
            }
        ).encode()
        + b"\n"
    )

    def connect():
        tcp_port = project.published_port("omny-logs", 10051)
        return tls.wrap_socket(
            socket.create_connection(("127.0.0.1", tcp_port), timeout=10),
            server_hostname="omny-logs",
        )

    check_db = project.logs_sql if after_claim else project.sql
    lock_query = f"SELECT count(*) FROM pg_locks WHERE relation='{table}'::regclass AND NOT granted"
    with project.block_writes(table, logs=after_claim), connect() as sock:
        sock.sendall(body)
        until(lambda: int(check_db(lock_query)) > 0, 8)
        require(
            project.sql(f"SELECT count(*) FROM sample_owners WHERE sample_id='{record}'")
            == ("1" if after_claim else "0"),
            "unexpected crash boundary",
        )
        project.compose("kill", "-s", "SIGKILL", "omny-logs")
        try:
            ack = sock.recv(256)
        except (ConnectionResetError, ssl.SSLError):
            ack = b""
        require(not ack, "unexpected ACK before commit")
    require(
        project.logs_sql(f"SELECT count(*) FROM log_receipts WHERE sample_id='{record}'") == "0",
        "uncommitted receipt survived process death",
    )
    project.up("omny-logs")
    with connect() as sock:
        sock.sendall(body)
        ack = json.loads(sock.makefile("rb").readline())
        require(ack["results"] == [{"sample_id": record, "status": "stored"}], "retry after crash")
    require(
        project.logs_sql(f"SELECT count(*) FROM vm_logs WHERE sample_id='{record}'") == "1",
        "lost replay",
    )
    print(record, "OK", flush=True)


@dataclass(frozen=True)
class IngestFixture:
    project: Project
    directory: Path
    password: str = field(repr=False)
    host: int
    other_host: int

    @classmethod
    def start(cls, project: Project, directory: Path):
        project.up("omny-server")
        password = secrets.token_hex(16)
        project.bootstrap(password)
        host, _ = project.host_item("stage1-main", "stage1-metric", 7)
        other, _ = project.host_item("stage1-other", "other-metric", 7)
        project.sql(f"UPDATE hosts SET proxyid=77 WHERE hostid={host}")
        project.compose("restart", "omny-server")
        project.up("omny-logs", "logs-secondary")
        return cls(project, directory, password, host, other)

    def environment(self) -> dict[str, str]:
        project = self.project
        return dict(
            os.environ,
            STAGE2_CERTS=str(self.directory),
            STAGE2_HOST=str(self.host),
            STAGE2_TCP=project.address("omny-logs", 10051),
            STAGE2_RPC=project.address("omny-logs", 9090),
            STAGE2_SERVER_RPC=project.address("omny-server", 9090),
            STAGE2_TOKEN=project.token,
            STAGE2_HTTP=project.url("omny-logs", 8080),
            STAGE2_SERVER_DSN=project.dsn(logs=False),
            STAGE2_LOGS_DSN=project.dsn(logs=True),
        )

    def verify_crash_recovery(self) -> None:
        for after_claim in (False, True):
            process_crash(self.project, self.directory, after_claim=after_claim)
