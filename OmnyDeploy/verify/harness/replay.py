"""Compatibility acceptance with the existing agent SQLite outbox and proxy spool."""

import json
import signal
import socket
import subprocess
import time
from urllib.request import urlopen

from verify.harness.clients import (
    AgentFixture,
    block_log_commit,
    free_port,
    process,
    send_record,
    wait_for_insert,
)
from verify.harness.project import (
    require,
    until,
)
from verify.harness.proxy_ack import assert_receipts, legacy_proxy_contract


def agent_replay(project, folder, direct_address=None, replacement=None):
    fixture = folder / "source.log"
    agent = AgentFixture(project, folder, fixture, direct_address)

    def log_count():
        return project.logs_sql("SELECT count(*) FROM vm_logs WHERE message='agent-replay'")

    with agent.start() as child:
        until(lambda: agent.rows("cursor"))
        with block_log_commit(project):
            fixture.write_text("agent-replay\n")
            until(lambda: agent.queued_logs())
            project.sql("UPDATE logs_route SET mode='forward'")
            wait_for_insert(project)
            if replacement:
                # The first send is already in flight. The next record must survive
                # upgrade without ever having reached the receiver.
                with fixture.open("a") as log:
                    log.write("agent-pending\n")
                # Stop the sender before the first in-flight request times out.
                until(lambda: len(agent.queued_logs()) == 2, 8, interval=0.05)
            child.send_signal(signal.SIGSTOP)
        until(lambda: log_count() == "1")
    records = agent.queued_logs()
    require(records, "agent consumed lost ACK")
    pending = sum(map(len, records.values()))
    queued = {json.loads(data)["message"]: key for key, data in records.items()}
    if replacement:
        require(
            set(queued) == {"agent-replay", "agent-pending"}, "unexpected outbox before upgrade"
        )
        require(
            project.logs_sql("SELECT count(*) FROM vm_logs WHERE message='agent-pending'") == "0",
            "pending agent log committed early",
        )
        (replacement / "omny-agent").replace(folder / "omny-agent")
    started = time.monotonic()
    with agent.start():
        until(lambda: not agent.queued_logs())
        if direct_address:
            fixture.rename(fixture.with_suffix(".log.1"))
            fixture.write_text("after-direct-rotation\n")
            until(
                lambda: (
                    project.logs_sql(
                        "SELECT count(*) FROM vm_logs WHERE message='after-direct-rotation'"
                    )
                    == "1"
                )
            )
            before = int(project.sql("SELECT count(*) FROM history_uint"))
            with block_log_commit(project):
                with fixture.open("a") as log:
                    log.write("waiting-for-log-ack\n")
                until(lambda: agent.queued_logs())
                until(lambda: int(project.sql("SELECT count(*) FROM history_uint")) > before)
            until(
                lambda: (
                    project.logs_sql(
                        "SELECT count(*) FROM vm_logs WHERE message='waiting-for-log-ack'"
                    )
                    == "1"
                )
            )

    require(
        log_count() == "1" and not agent.rows("rejected"), "agent replay duplicated or rejected"
    )
    if direct_address:
        actual = project.logs_sql(
            "SELECT message,sample_id FROM vm_logs WHERE message IN ('agent-replay','agent-pending') ORDER BY 1"
        )
        require(
            actual.splitlines() == [k + "|" + queued[k] for k in sorted(queued)],
            "outbox IDs changed",
        )
        assert_receipts(project, {key: "vm_log" for key in queued.values()})
    print(
        "Agent outbox replay OK",
        {"pending_bytes": pending, "drain_seconds": round(time.monotonic() - started, 3)},
        flush=True,
    )


class ProxyFixture:
    def __init__(self, project, folder):
        self.project = project
        self.folder = folder
        self.tcp, health = free_port(), free_port()
        cert = folder / "proxy"
        self.config = {
            "name": "stage2-proxy",
            "server": f"127.0.0.1:{project.port(9090)}",
            "trapper_listen": f"127.0.0.1:{self.tcp}",
            "health_listen": f"127.0.0.1:{health}",
            "tls": {
                "mode": "cert",
                "cert_file": str(cert / "tls.crt"),
                "key_file": str(cert / "tls.key"),
                "ca_file": str(cert / "ca.crt"),
                "server_name": "omny-server",
            },
            "spool": {"path": str(folder / "spool.dat"), "max_size_mb": 16, "flush_interval": "4s"},
        }

        self.status_url = f"http://127.0.0.1:{health}/status"

    def start(self):
        return process(self.folder, "proxy", self.config)

    def admit(self, kind, row, batch):
        ack = send_record(
            self.tcp, {"request": kind, "host": "stage1-main", "batch_id": batch, "data": [row]}
        )
        require(ack["results"][0]["status"] == "stored", str(ack))

    def status(self):
        try:
            with urlopen(self.status_url, timeout=2) as res:
                return json.load(res)
        except OSError:
            return {}

    def verify_outage(self, outage_host_id):
        project = self.project
        # Seal a log-only segment while Logs is down, then admit a later metric.
        project.compose("stop", "omny-logs")
        require(
            not subprocess.check_output(
                [*project.command, "ps", "-q", "--status", "running", "omny-logs"]
            ).strip(),
            "OmnyLogs still running",
        )
        with self.start():
            until(lambda: self.status().get("config_id"))
            log = {
                "sample_id": "is31-log",
                "clock": int(time.time()),
                "source": "is31",
                "message": "outage replay",
            }

            self.admit("log data", log, "is31")
            until(lambda: self.status().get("send_failures", 0) > 0)
            self.admit("log data", log, "is31")  # Simulate a lost Agent → Proxy ACK.
            self.admit(
                "agent data",
                {
                    "sample_id": "is31-metric",
                    "clock": int(time.time()),
                    "key": "stage1-metric",
                    "value": "7",
                },
                "is31",
            )
            until(
                lambda: (
                    project.sql(
                        "SELECT count(*) FROM history_uint WHERE sample_id='is31-metric' AND value=7"
                    )
                    == "1"
                )
            )
            require(self.status().get("queue", 0) >= 2, "queued logs disappeared during the outage")

        project.up("omny-logs")
        with self.start():
            until(lambda: self.status().get("queue") == 0)
            require(self.status().get("rejected") == 0, "unexpected rejection after outage replay")
        require(
            project.sql("SELECT count(*) FROM ingest_receipts WHERE sample_id='is31-metric'")
            == "1",
            "metric receipt count",
        )
        require(
            project.logs_sql("SELECT count(*) FROM log_receipts WHERE sample_id='is31-log'") == "1",
            "log receipt count",
        )
        require(
            project.logs_sql("SELECT count(*) FROM vm_logs WHERE sample_id='is31-log'") == "1",
            "log row count",
        )
        require(
            project.logs_sql(
                f"SELECT count(*) FROM vm_logs WHERE sample_id='is31-log' AND hostid={int(outage_host_id)} "
                "AND source='is31' AND message='outage replay'"
            )
            == "1",
            "unexpected log identity",
        )
        print(
            "IS-31 proxy outage OK: later metric committed during outage, one log after restart",
            flush=True,
        )


def proxy_replay(project, folder, outage_host_id=None, replacement=None, check_ownership=False):
    proxy = ProxyFixture(project, folder)
    if outage_host_id is not None and not replacement:
        proxy.verify_outage(outage_host_id)

    with proxy.start() as child:
        until(lambda: proxy.status().get("config_id"))
        with block_log_commit(project):
            for i in range(4):
                record = {"sample_id": "spool-" + str(i), "clock": int(time.time())}
                kind = "agent data" if i % 2 else "log data"
                record.update(
                    {"key": "stage1-metric", "value": "7"}
                    if i % 2
                    else {"source": "spool", "message": "spool replay"}
                )
                proxy.admit(kind, record, "sender")
            pending = proxy.status()["unconfirmed_bytes"]
            wait_for_insert(project)
            if check_ownership:
                lost = {
                    "sample_id": "proxy-lost",
                    "clock": int(time.time()),
                    "source": "test",
                    "message": "test",
                }
                # Drop the TCP answer and observe the queued item before killing the old process.
                before = proxy.status()["queue"]
                with socket.create_connection(("127.0.0.1", proxy.tcp), timeout=5) as conn:
                    body = {
                        "request": "log data",
                        "host": "stage1-main",
                        "batch_id": "lost",
                        "data": [lost],
                    }
                    conn.sendall(json.dumps(body).encode() + b"\n")
                    until(lambda: proxy.status()["queue"] > before, 5)
            child.send_signal(signal.SIGSTOP)
        until(lambda: project.logs_sql("SELECT count(*) FROM vm_logs WHERE source='spool'") == "2")
        require(
            project.sql("SELECT count(*) FROM history_uint WHERE sample_id LIKE 'spool-%'") == "2",
            "mixed metric commit",
        )
    if replacement:
        require(
            project.logs_sql("SELECT count(*) FROM log_receipts WHERE sample_id='proxy-lost'")
            == "0",
            "pending proxy log committed early",
        )
        (replacement / "omny-proxy").replace(folder / "omny-proxy")
    started = time.monotonic()
    with proxy.start():
        until(
            lambda: proxy.status().get("last_success", 0) > 0 and proxy.status().get("queue") == 0
        )
        require(proxy.status()["rejected"] == 0, "spool rejected replay")
        expected = {"spool-" + str(i): "metric" if i % 2 else "vm_log" for i in range(4)}
        if check_ownership:
            expected["proxy-lost"] = "vm_log"
        assert_receipts(project, expected)
        if check_ownership:
            legacy_proxy_contract(project, folder, proxy.tcp, proxy.status, send_record, lost)
    require(
        project.logs_sql("SELECT count(*) FROM vm_logs WHERE source='spool'") == "2",
        "duplicate logs",
    )
    require(
        project.sql("SELECT count(*) FROM history_uint WHERE sample_id LIKE 'spool-%'") == "2",
        "duplicate metrics",
    )
    print(
        "Mixed proxy spool replay OK",
        {"pending_bytes": pending, "drain_seconds": round(time.monotonic() - started, 3)},
        flush=True,
    )
    if outage_host_id is not None and replacement:
        # Exercise the upgraded proxy with an independent spool. Keep the
        # collision journal intact for diagnostics until the stand exits.
        proxy.config["spool"]["path"] = str(folder / "outage.dat")
        proxy.verify_outage(outage_host_id)
