"""Issue 35. Real Agent outbox, two databases and a separately cut control network."""

import json
import os
import secrets
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from pathlib import Path

from verify.harness.catalogue import CatalogueChecks, DirectLogs, lease, metrics, wait_for_lease
from verify.harness.catalogue_changes import CatalogueChanges
from verify.harness.clients import (
    AgentFixture,
    block_log_commit,
    wait_for_insert,
)
from verify.harness.fixtures import AUTONOMY_HOSTS, LogServer, identities, logs_model, logs_port
from verify.harness.gotest import LogsTests
from verify.harness.project import (
    DEPLOY,
    RELEASE_020,
    ROOT,
    Project,
    export_revision,
    output,
    request,
    require,
    run,
    until,
    workspace,
)


def build_clients(folder: Path) -> None:
    for component, cmd in [("Agent", "agent"), ("Logs", "logs-activate")]:
        run(
            "go",
            "build",
            "-o",
            folder / ("omny-" + cmd),
            "./cmd/omny-" + cmd,
            cwd=ROOT / ("Omny" + component),
        )
    release = folder / "release"
    export_revision(release, RELEASE_020, "OmnyAgent", "OmnyPkg", "OmnyProto")
    run("go", "build", "-o", folder / "old-agent", "./cmd/omny-agent", cwd=release / "OmnyAgent")
    run("go", "test", "-race", "-c", "-o", folder / "verify", "./verify", cwd=ROOT / "OmnyLogs")
    run(
        "go",
        "build",
        "-o",
        folder / "relay",
        Path(__file__).parent / "controlrelay/main.go",
        env=dict(os.environ, GOOS="linux", CGO_ENABLED="0"),
    )


def check_compose_dependencies() -> None:
    for files in [
        ("docker-compose.yml", "docker-compose.logs.yml", "docker-compose.logs-ingest.yml"),
        ("docker-compose.prod.yml", "docker-compose.prod-logs.yml"),
    ]:
        args = [
            part
            for file in (*files, "docker-compose.logs-autonomy.yml")
            for part in ("-f", str(DEPLOY / file))
        ]
        rendered = run(
            "docker",
            "compose",
            *args,
            "config",
            "--format",
            "json",
            env=dict(
                os.environ,
                OMNY_SERVER_IMAGE=os.environ["STAND_SERVER_IMAGE"],
                OMNY_LOGS_IMAGE=os.environ["STAND_LOGS_IMAGE"],
                OMNY_FRONTEND_IMAGE="fixture",
            ),
            capture_output=True,
            text=True,
        )
        services = json.loads(rendered.stdout)["services"]
        for name in ("omny-server", "omny-logs", "logs-migrate"):
            expected = os.environ[
                "STAND_SERVER_IMAGE" if name == "omny-server" else "STAND_LOGS_IMAGE"
            ]
            require(services[name]["image"] == expected, f"{files}: wrong {name} image")
        dependencies = services["omny-logs"]["depends_on"]
        require(
            "omny-server" not in dependencies and "logs-writer-role" in dependencies,
            "Compose dependency",
        )


def configure_network(
    config, name, folder, *, hosts=("stage1-main", "stage1-other", "stage1-delete")
):
    """The relay is the only route to Server from both receivers."""
    services = config["services"]
    agent_address = f"127.0.0.1:{logs_port()}"
    LogServer.from_certificates(
        folder,
        hosts=hosts,
        agent_address=agent_address,
        separate=True,
    ).write(folder)
    server = services["omny-server"]
    server["image"] = os.environ["STAND_SERVER_IMAGE"]
    server["healthcheck"]["start_period"] = "60s"
    server_port = logs_port()
    while agent_address.endswith(f":{server_port}"):
        server_port = logs_port()
    server["ports"].append(f"127.0.0.1:{server_port}:10051")
    # Keep monitoring in the project for cleanup after the stock restart.
    # The two receivers use only storage and control during the outage.
    server["networks"]["default"] = {"aliases": ["server-upstream"]}
    for network in ("control", "storage"):
        config["networks"][network] = {"name": name + "-" + network}
    services["relay"] = {
        "image": "postgres:16-alpine",
        "entrypoint": ["/relay"],
        "volumes": [f"{folder}/relay:/relay:ro"],
        "networks": {"default": {}, "control": {"aliases": ["omny-server"]}},
    }
    services["postgres-logs"]["networks"] = ["default", "storage"]
    for key in ("logs-migrate", "omny-logs", "logs-secondary"):
        services[key]["image"] = os.environ["STAND_LOGS_IMAGE"]
    for key in ("omny-logs", "logs-secondary"):
        logs = services[key]
        logs["networks"] = ["storage", "control"]
        logs["depends_on"].pop("omny-server", None)
        logs["environment"].update(
            LOGS_CONTROL_ADDR="omny-server:9091",
            LOGS_CONTROL_RESOLVE_ON_DIAL="true",
            LOGS_ADAPTER_FINGERPRINT="",
            LOGS_STATE_DIR="/state",
        )
        logs["healthcheck"]["test"][-1] = "http://127.0.0.1:8080/healthz"
        logs["ports"] = ["127.0.0.1::8080"]
        volume = "logs_witness" if key == "omny-logs" else key
        config["volumes"][volume] = {}
        logs["volumes"].append(volume + ":/state")
        init = key + "-init"
        services[init] = {
            "image": "postgres:16-alpine",
            "volumes": [volume + ":/state"],
            "entrypoint": ["sh", "-ec", "chmod 700 /state && chown 65534 /state"],
        }
        logs["depends_on"][init] = {"condition": "service_completed_successfully"}
    services["logs-secondary"]["ports"].append("127.0.0.1::10051")
    services["omny-logs"]["ports"].extend([agent_address + ":10051", "127.0.0.1::9090"])

    return agent_address


def remove_initializer(stock, env, *, expected):
    service = "logs-state-init"
    try:
        cid = run(
            *stock, "ps", "-aq", service, env=env, capture_output=True, text=True
        ).stdout.strip()
        if not cid:
            require(not expected, "missing logs-state-init")
            return
        mounts = json.loads(output("docker", "inspect", "--format", "{{json .Mounts}}", cid))
        volumes = {m["Destination"]: m["Name"] for m in mounts if m["Type"] == "volume"}
        data = volumes["/var/lib/postgresql/data"]
        witness = volumes["/state"]
        print(
            f"Initializer project={stock[3]} container={cid} data={data} witness={witness}",
            flush=True,
        )
    finally:
        run(*stock, "rm", "-sfv", service, env=env)
    remaining = set(output("docker", "volume", "ls", "-q").splitlines())
    require(data not in remaining, f"initializer volume leaked: {data}")
    require(witness in remaining, "witness missing after initializer cleanup")


@contextmanager
def stock_restart(stock, env):
    error = None
    try:
        yield
    except BaseException as exc:
        error = exc
        raise
    finally:
        try:
            remove_initializer(stock, env, expected=error is None)
        except Exception as cleanup:
            if error is None:
                raise
            error.add_note(f"Cleanup of logs-state-init failed: {cleanup}")


class AutonomyScenario:
    def __init__(self, project: Project, folder: Path, address: str, fingerprints: dict[str, str]):
        self.fingerprints = fingerprints
        self.project = project
        self.folder = folder
        self.address = address

    def check_proxy(self, phase):
        project = self.project
        folder = self.folder
        env = dict(
            os.environ,
            STAGE2_CERTS=str(folder),
            STAGE2_HOST=str(self.proxied),
            AUTONOMY_ASSIGNMENT=str(folder / "assignment"),
            AUTONOMY_PHASE=phase,
        )
        if phase == "configure":
            env["SNAPSHOT_ADDR"] = f"127.0.0.1:{project.port(9090)}"
        else:
            env["STAGE2_RPC"] = project.address("omny-logs", 9090)
        LogsTests(env).run_binary(folder / "verify", "TestOfflineIdentityAndAssignment")

    def activate(self):
        project = self.project
        folder = self.folder
        project.up("omny-server")
        project.bootstrap(secrets.token_hex(16))
        host, _ = project.host_item("stage1-other", "agent.ping", 7)
        self.disposable, _ = project.host_item("stage1-delete", "agent.ping", 7)
        self.proxied, _ = project.host_item("stage1-main", "stage1-metric", 7)
        project.sql(f"UPDATE hosts SET proxyid=77 WHERE hostid={self.proxied}")
        project.compose("restart", "omny-server")
        project.up("omny-server")

        self.check_proxy("configure")
        project.up("relay", "omny-logs", "logs-secondary")
        until(lambda: project.logs_sql("SELECT generation>0 FROM logs_access") == "t")
        env = dict(
            os.environ,
            SERVER_ADMIN_DSN=project.dsn(logs=False),
            LOGS_ADMIN_DSN=project.dsn(logs=True),
        )
        for replica in ("omny-logs", "logs-secondary"):
            url = project.url(replica, 8080)
            require(
                request(url, "/healthz")[0] == 200
                and request(url, "/readyz")[0] == 503
                and request(url, f"/api/v1/logs?hostid={host}", project.token)[0] == 503,
                "unapproved access",
            )
        run(folder / "omny-logs-activate", env=env)
        project.compose("restart", "omny-logs", "logs-secondary")

        self.logs = DirectLogs(project, self.address, host, folder / "agent")
        self.agent = AgentFixture(
            project, folder, folder / "new.log", self.address, autonomous=True
        )
        return env

    def run(self):
        env = self.activate()
        original = self.verify_outages()
        checks = CatalogueChecks(
            self.project, self.folder, self.logs, self.disposable, original, self.fingerprints
        )
        changes = CatalogueChanges(self.project, self.folder, self.logs)
        changes.first_delivery()
        changes.measure()
        checks.verify_catalogue_repair()
        checks.verify_host_reuse()
        checks.verify_policy_change(env)
        LogsTests(dict(os.environ, SNAPSHOT_FIXTURE_DSN=env["LOGS_ADMIN_DSN"])).run(
            "./internal/snapshot", "TestRestoreRejectsPartialState"
        )

    def verify_stock_restart(self):
        # Reuse the primary's two volumes with the unmodified local Compose files.
        project = self.project
        primary = project.url("omny-logs", 8080)
        until(lambda: lease(primary).get("remaining_ms", 0) > 49000)
        previous = lease(primary)["remaining_ms"]
        project.compose("stop", "omny-server", "omny-logs", "logs-secondary", "relay")
        files = (
            "docker-compose.yml",
            "docker-compose.logs.yml",
            "docker-compose.logs-ingest.yml",
            "docker-compose.logs-autonomy.yml",
        )
        args = [part for file in files for part in ("-f", DEPLOY / file)]
        env = dict(
            os.environ,
            OMNY_SERVER_IMAGE=os.environ["STAND_SERVER_IMAGE"],
            OMNY_LOGS_IMAGE=os.environ["STAND_LOGS_IMAGE"],
            LOGS_CONTROL_ADDR="omny-server:9091",
            LOGS_PORT="0",
            LOGS_TRAPPER_PORT="0",
            LOGS_RPC_PORT="0",
        )
        stock = ("docker", "compose", "-p", project.name, *args)
        with stock_restart(stock, env):
            run(*stock, "up", "-d", "--wait", "--no-build", "omny-logs", env=env)
            require(
                not output(*project.command, "ps", "-q", "omny-server"),
                "stock Compose restarted Server",
            )
            url = project.url("omny-logs", 8080)
            state = wait_for_lease(url, previous_ms=previous)
            require(
                metrics(url)["snapshot"]["restored"] == 1 and self.logs.page(url)[0] == 200,
                "stock volume restore",
            )
        print(
            f"Stock Compose offline startup PASS server=off restored=1 GET=200 remaining_ms={previous}->{state['remaining_ms']}",
            flush=True,
        )

    def verify_outages(self):
        project = self.project
        primary = project.url("omny-logs", 8080)
        secondary = project.url("logs-secondary", 8080)
        for url in (primary, secondary):
            wait_for_lease(url)
        self.check_proxy("reserve")
        until(
            lambda: (
                project.logs_sql("SELECT conflict FROM log_claims WHERE sample_id='proxy-reserved'")
                == "f"
            )
        )
        with self.agent.start():
            until(lambda: metrics(primary).get("namespace_issued", 0) > 0)

            row = self.cut_control(primary, secondary)
            race_id = self.check_concurrent_delivery(row)
            self.check_control_counters(primary, secondary)
            primary = self.restart_offline(primary, row, race_id)
            self.expire_during_insert(primary, row)
        project.up("omny-server")
        until(lambda: self.logs.page(primary)[0] == 200)
        print("Expiry and background recovery PASS", flush=True)

        self.check_agent_recovery(primary)
        self.verify_control_recovery(row)
        return row

    def verify_control_recovery(self, row):
        project = self.project
        checks = CatalogueChecks(
            project, self.folder, self.logs, self.disposable, row, self.fingerprints
        )
        checks.wait_replicas()
        pending = checks.fresh("relay-retry")
        project.compose("stop", "relay")
        time.sleep(65)
        project.connect()
        require(project.request("/hosts"), "Server HTTP down")
        for url in checks.urls():
            require(not lease(url)["trusted"], "expired snapshot still trusted")
        checks.assert_blocked(pending)
        cursor = project.sql("SELECT revision FROM logs_catalog_version")
        start = time.monotonic()
        project.compose("start", "relay")
        for url in checks.urls():
            remaining = 30 - (time.monotonic() - start)
            state = wait_for_lease(url, timeout=remaining)
            require(
                str(state["cursor"]) == cursor
                and self.logs.page(url)[0] == 200
                and time.monotonic() - start < 30,
                "control recovery exceeded the browser deadline or returned a stale snapshot",
            )
        elapsed = time.monotonic() - start
        for address in (self.logs.address, project.address("logs-secondary", 10051)):
            ack = self.logs.send_batch([pending], address)["results"][0]
            require(ack["status"] == "stored", "relay retry failed")
        checks.assert_delivery(pending, self.logs.host)
        print(f"Control restored replicas=2 recovery={elapsed:.3f}s PASS", flush=True)

    def cut_control(self, primary, secondary):
        project = self.project
        source = self.agent.source
        project.compose("stop", "relay")
        project.connect()
        require(project.request("/hosts"), "Server HTTP down")
        with block_log_commit(project):
            source.write_text("offline-first\n")
            wait_for_insert(project)

            ((key, raw),) = self.agent.queued_logs().items()
            row = json.loads(raw)
            require(
                key.startswith("ol1:") and len(key) == 134 and key == row["sample_id"],
                "no autonomous ID",
            )
            require(
                project.logs_sql("SELECT count(*) FROM log_receipts") == "0", "premature commit"
            )
        until(lambda: project.logs_sql("SELECT count(*) FROM vm_logs") == "1")
        for url in (primary, secondary):
            status, page = self.logs.page(url)
            require(
                status == 200 and page["result"][0]["message"] == "offline-first", "offline page"
            )
        self.check_proxy("offline")

        return row

    def check_concurrent_delivery(self, row):
        project = self.project
        key = row["sample_id"]
        require(self.logs.send(row)["status"] == "stored", "duplicate")
        require(
            self.logs.send(dict(row, message="changed"))["reason"] == "sample_id_conflict",
            "conflict",
        )
        fresh = dict(row, sample_id=key[:-64] + secrets.token_hex(32), message="race")
        other = dict(row, sample_id="ol1:" + secrets.token_hex(16) + key[36:])
        batch = [row, fresh, dict(row, sample_id="offline"), other]
        peer = project.address("logs-secondary", 10051)
        with ThreadPoolExecutor(max_workers=2) as pool:
            race = pool.submit(self.logs.send_batch, [fresh], peer)
            mixed = self.logs.send_batch(batch)
            require(race.result()["results"][0]["status"] == "stored", "replica replay")
        require(
            [entry["status"] for entry in mixed["results"]]
            == ["stored", "stored", "retry", "rejected"]
            and mixed["results"][-1]["reason"] == "sample_id_conflict"
            and "processed: 2; failed: 2; total: 4" in mixed["info"],
            "mixed ACK",
        )
        require(
            project.logs_sql("SELECT count(*) FROM vm_logs WHERE message='race'") == "1",
            "replica duplication",
        )
        print("Mixed batch and cross-replica delivery PASS", flush=True)
        require(
            project.logs_sql("SELECT count(*) FROM log_claims WHERE sample_id='offline'") == "1",
            "missing claim",
        )
        return fresh["sample_id"]

    @staticmethod
    def check_control_counters(primary, secondary):
        for url in (primary, secondary):
            counters = metrics(url)
            require(
                counters["request_control_attempts"] == 0
                and counters["background_control_attempts"] > 0,
                "control RPC boundary",
            )
            print(
                "Request/background control attempts",
                counters["request_control_attempts"],
                counters["background_control_attempts"],
                flush=True,
            )
        print(
            "Isolated control, first Agent ol1, two readers, replay and conflict PASS", flush=True
        )

    def verify_offline_receipts(self, original, race_id):
        project = self.project
        after = project.logs_sql("SELECT sample_id FROM vm_logs WHERE message='after-restart'")
        require(after.startswith("ol1:") and len(after) == 134, "missing restart ID")
        expected = {
            original: self.logs.host,
            race_id: self.logs.host,
            after: self.logs.host,
            "offline": self.logs.host,
            "proxy-reserved": self.proxied,
        }
        actual = project.logs_sql("""SELECT sample_id,l.hostid,r.source_address->>'HostID'
            FROM log_receipts r FULL JOIN vm_logs l USING(sample_id)""")
        require(
            len(expected) == 5
            and sorted(actual.splitlines())
            == sorted(f"{key}|{host}|{host}" for key, host in expected.items()),
            "offline receipt IDs or hosts differ",
        )
        owners = project.sql("""SELECT sample_id,kind FROM sample_owners
            WHERE sample_id IN ('offline','proxy-reserved') OR sample_id LIKE 'ol1:%' ORDER BY 1""")
        require(
            owners.splitlines() == ["offline|vm_log", "proxy-reserved|vm_log"],
            "invalid Server reservations",
        )
        require(
            project.sql("""SELECT count(*) FROM ingest_receipts
            WHERE sample_id IN ('offline','proxy-reserved') OR sample_id LIKE 'ol1:%'""")
            == "0",
            "metric conflict",
        )

    def restart_offline(self, primary, row, race_id):
        project = self.project
        source = self.agent.source
        project.up("relay")
        until(lambda: self.logs.send(dict(row, sample_id="offline"))["status"] == "stored")
        until(lambda: lease(primary).get("remaining_ms", 0) > 49000)
        project.compose("stop", "omny-server")
        before = lease(primary)["remaining_ms"]
        project.compose("restart", "omny-logs")
        primary = project.url("omny-logs", 8080)
        after = wait_for_lease(primary, previous_ms=before)["remaining_ms"]
        require(metrics(primary)["request_control_attempts"] == 0, "restart RPC")
        require(not output(*project.command, "ps", "-q", "omny-server"), "Server restarted")
        status, page = self.logs.page(primary)
        require(
            self.logs.send(row)["status"] == "stored"
            and status == 200
            and any(entry["message"] == "offline-first" for entry in page["result"]),
            "restart replay",
        )
        with source.open("a") as log:
            log.write("after-restart\n")
        until(
            lambda: (
                project.logs_sql("SELECT count(*) FROM vm_logs WHERE sample_id LIKE 'ol1:%'") == "3"
            ),
            25,
        )
        self.verify_offline_receipts(row["sample_id"], race_id)
        require(metrics(primary)["request_control_attempts"] == 0, "offline read/write RPC")
        print("Server stopped, remaining_ms", before, after, "5 receipts and rows PASS", flush=True)

        return primary

    def expire_during_insert(self, primary, row):
        project = self.project
        key = row["sample_id"]
        # Hold an INSERT over the exact expiry boundary, then inspect the
        # rolled-back receipt from a different SQL session.
        until(lambda: lease(primary).get("remaining_ms", 0) < 11000, 65)
        blocked = dict(row, sample_id=key[:-64] + secrets.token_hex(32), message="blocked")
        with ThreadPoolExecutor(max_workers=1) as pool, block_log_commit(project):
            reply = pool.submit(self.logs.send, blocked)
            wait_for_insert(project)
            until(lambda: self.logs.page(primary)[0] == 503, 16)
            require(reply.result()["status"] == "retry", "expired write acknowledged")
        require(
            project.logs_sql("SELECT count(*) FROM log_receipts") == "5"
            and project.logs_sql("SELECT count(*) FROM vm_logs WHERE message='blocked'") == "0",
            "partial commit",
        )
        print("Lease expired while blocked PASS", flush=True)
        require(
            self.logs.send(row)["status"] == "retry"
            and request(primary, "/readyz")[0] == 503
            and request(primary, "/healthz")[0] == 200,
            "expiry",
        )

    def check_agent_recovery(self, primary):
        project = self.project
        source = self.agent.source
        require(
            self.agent.config["ServerActive"] == f"127.0.0.1:{project.port(10051)}",
            "outbox recipient changed",
        )
        issued = metrics(primary).get("namespace_issued", 0)
        with self.agent.start():
            until(lambda: metrics(primary).get("namespace_issued", 0) > issued)
            project.compose("stop", "omny-logs", "logs-secondary")
            before = int(project.sql("SELECT count(*) FROM history_uint"))
            with source.open("a") as log:
                log.write("logs-unavailable\n")

            key = until(self.agent.pending_extended_id)
            until(lambda: int(project.sql("SELECT count(*) FROM history_uint")) > before)

        self.agent.check_legacy_rollback(key)
        project.compose("start", "omny-logs", "logs-secondary")
        with self.agent.start():
            until(lambda: not self.agent.pending_extended_id())
        require(
            project.logs_sql("SELECT sample_id FROM vm_logs WHERE message='logs-unavailable'")
            == key,
            "lost queued identity",
        )
        require(
            project.logs_sql(f"SELECT count(*) FROM log_receipts WHERE sample_id='{key}'") == "1",
            "pending log receipt missing",
        )
        require(
            project.sql(f"SELECT count(*) FROM ingest_receipts WHERE sample_id='{key}'") == "0",
            "queued log owned by metric",
        )
        print("Both Logs stopped, independent metrics and Agent restart PASS", flush=True)


def verify():
    with workspace() as folder:
        build_clients(folder)
        name = "omny-autonomy-" + secrets.token_hex(4)
        fingerprints = identities(folder, ("replacement",))
        config = logs_model(folder, name, fingerprints)
        check_compose_dependencies()
        address = configure_network(config, name, folder, hosts=AUTONOMY_HOSTS)
        with Project(name, folder, config) as project:
            scenario = AutonomyScenario(project, folder, address, fingerprints)
            scenario.run()
            scenario.verify_stock_restart()
        remaining = output(
            "docker", "network", "ls", "-q", "--filter", f"label=com.docker.compose.project={name}"
        )
        require(not remaining, f"Compose networks leaked after {name}: {remaining}")


if __name__ == "__main__":
    verify()
