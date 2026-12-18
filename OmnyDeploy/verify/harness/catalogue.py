"""Health probes and catalogue checks against two activated Logs replicas."""

import secrets
import ssl
import time
from dataclasses import dataclass
from pathlib import Path
from urllib.error import URLError

from verify.harness.clients import send_record
from verify.harness.fixtures import AUTONOMY_HOSTS, LogServer
from verify.harness.project import Project, request, require, run, until


def metrics(url):
    return request(url, "/metrics")[1]["ingest"]


def lease(url):
    return metrics(url)["snapshot"]["lease"]


def wait_for_lease(url, *, previous_ms=None, timeout=30):
    """Wait only during startup. Reject a renewed lease while control is offline."""
    start = time.monotonic()
    if previous_ms is not None:
        timeout = min(timeout, previous_ms / 1000)
    deadline = start + timeout

    def probe(path):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError(f"{path}: startup deadline reached")
        return request(url, path, timeout=min(3, remaining))

    last = "no HTTP response"
    while time.monotonic() - start < timeout:
        try:
            health, _ = probe("/healthz")
            last = f"healthz={health}"
            if health == 200:
                status, body = probe("/metrics")
                ingest = body.get("ingest", {}) if status == 200 else {}
                snapshot = ingest.get("snapshot", {})
                state = snapshot.get("lease", {})
                restored = snapshot.get("restored")
                last = f"metrics={status}, lease={state}, restored={restored}"
                if previous_ms is not None:
                    require(not ingest.get("restore_unavailable"), "snapshot restore failed")
                    if restored is not None:
                        require(restored == 1, "unexpected restoration count")
                    if "remaining_ms" in state:
                        require(
                            0 < state["remaining_ms"] < previous_ms, "lease extended or expired"
                        )
                if state.get("trusted") and (previous_ms is None or restored == 1):
                    ready, _ = probe("/readyz")
                    last += f", readyz={ready}"
                    if ready == 200 and time.monotonic() < deadline:
                        return state
        except (URLError, ConnectionError, TimeoutError) as error:
            last = str(error)
        time.sleep(max(0, min(0.25, deadline - time.monotonic())))
    raise TimeoutError(f"{url}: snapshot startup timed out: {last}")


class DirectLogs:
    def __init__(self, project: Project, address: str, host: int, cert: Path, name="stage1-other"):
        self.name = name
        self.project = project
        self.address = address
        self.host = host
        self.tls = ssl.create_default_context(cafile=str(cert / "ca.crt"))
        self.tls.load_cert_chain(cert / "tls.crt", cert / "tls.key")

    def page(self, url):
        return request(url, f"/api/v1/logs?hostid={self.host}", self.project.token)

    def send_batch(self, rows, target=None):
        target = target or self.address
        batch = secrets.token_hex(8)
        body = {"request": "log data", "batch_id": batch, "host": self.name, "data": rows}
        ack = send_record(
            int(target.rsplit(":", 1)[1]), body, self.tls, server_name="omny-logs", timeout=20
        )
        require(ack["batch_id"] == batch, "wrong batch")
        require(
            [entry["sample_id"] for entry in ack["results"]] == [row["sample_id"] for row in rows],
            "missing or reordered result",
        )
        return ack

    def send(self, row):
        return self.send_batch([row])["results"][0]


@dataclass
class CatalogueChecks:
    project: Project
    folder: Path
    logs: DirectLogs
    disposable: int
    original: dict
    fingerprints: dict[str, str]

    def urls(self):
        return [self.project.url(name, 8080) for name in ("omny-logs", "logs-secondary")]

    def wait_replicas(self):
        for url in self.urls():
            wait_for_lease(url, timeout=45)

    def fresh(self, message, host="stage1-other"):
        return dict(
            self.original,
            host=host,
            message=message,
            sample_id=self.original["sample_id"][:-64] + secrets.token_hex(32),
        )

    def assert_blocked(self, row, client=None):
        client = client or self.logs
        for url in self.urls():
            require(
                request(url, "/readyz")[0] == 503 and client.page(url)[0] == 503,
                "untrusted catalogue served reads",
            )
        for address in (self.logs.address, self.project.address("logs-secondary", 10051)):
            result = client.send_batch([row], address)["results"][0]
            require(result["status"] == "retry", f"untrusted write: {result}")

    def verify_catalogue_repair(self):
        project = self.project
        self.wait_replicas()
        host = self.disposable
        revision = project.logs_sql(f"SELECT revision FROM log_hosts WHERE hostid={host}")
        client = DirectLogs(
            project, self.logs.address, host, self.folder / "agent", "stage1-delete"
        )
        for damage, statement in [
            ("missing", "DELETE FROM log_hosts"),
            ("deleted", "UPDATE log_hosts SET deleted=true"),
            ("stale", "UPDATE log_hosts SET revision=0"),
        ]:
            project.compose("stop", "omny-logs", "logs-secondary")
            high = int(project.logs_sql("SELECT high FROM logs_access"))
            project.logs_sql(f"{statement} WHERE hostid={host}")
            project.up("omny-logs", "logs-secondary")
            # A new challenge and a successful Sync with an unchanged cursor
            # must leave an inconsistent local catalogue fenced.
            until(lambda high=high: int(project.logs_sql("SELECT high FROM logs_access")) > high)
            for url in self.urls():

                def fenced(url=url):
                    values = metrics(url)
                    return (
                        values.get("catalog_lag") == 0 and values["snapshot"].get("fenced", 0) > 0
                    )

                until(fenced, 45)
            row = self.fresh(f"repair-{damage}", client.name)
            self.assert_blocked(row, client)
            project.logs_sql(f"""INSERT INTO log_hosts(hostid,deleted,revision) VALUES({host},false,{revision})
                ON CONFLICT(hostid) DO UPDATE SET deleted=false,revision=excluded.revision""")
            self.wait_replicas()
            require(client.send(row)["status"] == "stored", "repair delivery")
            require(client.send(row)["status"] == "stored", "repair replay")
            self.assert_delivery(row, host)
            for url in self.urls():
                status, page = client.page(url)
                require(
                    status == 200
                    and sum(r["message"] == row["message"] for r in page["result"]) == 1,
                    "repaired read",
                )
            print(f"Catalogue {damage} fenced through Refresh and Sync PASS", flush=True)

    def assert_delivery(self, row, host):
        key = row["sample_id"]
        require(
            self.project.logs_sql(f"""SELECT count(*) FROM log_receipts r JOIN vm_logs l USING(sample_id)
        WHERE sample_id='{key}' AND l.hostid={host} AND r.source_address->>'HostID'='{host}'""")
            == "1",
            f"missing delivery {key}",
        )
        require(
            self.project.sql(f"""SELECT NOT EXISTS(SELECT FROM sample_owners WHERE sample_id='{key}')
          AND NOT EXISTS(SELECT FROM ingest_receipts WHERE sample_id='{key}')""")
            == "t",
            f"extended ID in Server {key}",
        )

    def wait_catalogue(self):
        cursor = int(self.project.sql("SELECT revision FROM logs_catalog_version"))
        for url in self.urls():

            def current(url=url):
                state = lease(url)
                return state.get("trusted") and state.get("cursor") == cursor

            until(current, 45)

    def verify_host_reuse(self):
        project = self.project
        removed = DirectLogs(
            project, self.logs.address, self.disposable, self.folder / "agent", "stage1-delete"
        )
        original = self.fresh("before-delete", removed.name)
        require(removed.send(original)["status"] == "stored", "host A fixture")
        self.assert_delivery(original, removed.host)
        project.compose("stop", "relay")
        project.sql(f"DELETE FROM hosts WHERE hostid={removed.host}")
        pending = [self.fresh(f"survivor-{i}") for i in range(2)]
        require(self.logs.send(pending[0])["status"] == "stored", "host B offline")
        project.up("relay")
        self.wait_catalogue()
        for url in self.urls():
            status, page = removed.page(url)
            require(status == 200 and page["total"] == 0 and not page["result"], "old host exposed")
        require(removed.send(original)["status"] == "stored", "lost receipt on deletion")
        require(
            removed.send(self.fresh("after-delete", removed.name))["reason"] == "unknown_host",
            "accepted deleted host",
        )
        new = int(
            project.sql(
                "INSERT INTO hosts(name) VALUES('stage1-delete') RETURNING hostid"
            ).splitlines()[0]
        )
        require(new != removed.host, "reused host ID")
        self.wait_catalogue()
        for url in self.urls():
            status, page = request(url, f"/api/v1/logs?hostid={new}", project.token)
            require(
                status == 200 and not page["result"] and page["total"] == 0,
                "old rows exposed to new host",
            )
        require(
            removed.send(original)["reason"] == "incarnation_unconfirmed", "old identity accepted"
        )
        for row in pending:
            require(self.logs.send(row)["status"] == "stored", "host B replay")
            self.assert_delivery(row, self.logs.host)
        print("Host removal, reuse and unaffected host delivery PASS", flush=True)

    def verify_policy_change(self, env):
        project = self.project

        LogServer(
            self.fingerprints,
            agent="replacement",
            hosts=AUTONOMY_HOSTS,
            agent_address=self.logs.address,
            separate=True,
            epoch=2,
        ).write(self.folder)
        project.compose("restart", "omny-server")
        project.up("omny-server")
        until(
            lambda: (
                project.logs_sql(
                    "SELECT epoch=2 AND content=barrier AND generation>invalid_through FROM logs_access"
                )
                == "t"
            )
        )
        self.assert_blocked(self.original)
        project.compose("restart", "omny-logs", "logs-secondary")
        project.up("omny-logs", "logs-secondary")
        self.assert_blocked(self.original)
        run(self.folder / "omny-logs-activate", env=env)
        project.compose("restart", "omny-logs", "logs-secondary")
        self.wait_replicas()
        replacement = DirectLogs(
            project, self.logs.address, self.logs.host, self.folder / "replacement"
        )
        for address in (self.logs.address, project.address("logs-secondary", 10051)):
            denied = self.logs.send_batch([self.original], address)["results"][0]
            require(
                denied["status"] == "rejected" and denied["reason"] == "source_mismatch",
                str(denied),
            )
            require(
                replacement.send_batch([self.original], address)["results"][0]["status"]
                == "stored",
                "new certificate replay",
            )
        self.assert_delivery(self.original, self.logs.host)
        print("Epoch fence, restart and certificate replacement PASS", flush=True)
