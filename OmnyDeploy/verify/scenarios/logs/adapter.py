"""Compatibility acceptance with the existing agent SQLite outbox and proxy spool."""

import argparse
import copy
import os
import secrets
import ssl
import time
from concurrent.futures import ThreadPoolExecutor

from verify.harness.clients import block_log_commit, send_record
from verify.harness.fixtures import configure_adapter, logs_model
from verify.harness.project import (
    ROOT,
    Project,
    export_revision,
    request,
    require,
    run,
    until,
    workspace,
)
from verify.harness.replay import agent_replay, proxy_replay


def verify_pause(project, body, tls):
    with ThreadPoolExecutor(max_workers=2) as workers:
        with block_log_commit(project, local=True):
            delivery = workers.submit(send_record, project.port(10051), body, tls)
            until(
                lambda: (
                    project.sql(
                        "SELECT count(*) FROM pg_locks WHERE relation='vm_logs'::regclass AND NOT granted"
                    )
                    != "0"
                ),
                8,
            )
            pause = workers.submit(project.sql, "UPDATE logs_route SET mode='paused'")
            until(
                lambda: (
                    project.sql(
                        "SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE 'UPDATE logs_route%'"
                    )
                    != "0"
                ),
                5,
            )
        require("failed: 0;" in delivery.result()["info"], "accepted local batch lost during drain")
        pause.result()
    project.compose("restart", "omny-server")
    project.up("omny-server")
    project.connect()
    require(
        send_record(project.port(10051), body, tls)["response"] == "failed",
        "pause lost after restart",
    )
    require(project.sql("SELECT count(*) FROM vm_logs WHERE source='legacy'") == "1", "local route")


def verify(project, folder):
    project.up("omny-server")
    project.bootstrap(secrets.token_hex(16))
    host, _ = project.host_item("stage1-main", "stage1-metric", 7)
    project.host_item("stage1-other", "other-metric", 7)
    project.sql(f"UPDATE hosts SET proxyid=77 WHERE hostid={host}")
    project.up("omny-logs", "server-secondary")
    tls = ssl.create_default_context(cafile=str(folder / "agent/ca.crt"))
    tls.load_cert_chain(folder / "agent/tls.crt", folder / "agent/tls.key")
    body = {
        "request": "log data",
        "host": "stage1-main",
        "data": [{"source": "legacy", "message": "local"}],
    }
    verify_pause(project, body, tls)
    agent_replay(project, folder)
    proxy_replay(project, folder)
    body["data"] = [
        {"source": "legacy", "message": str(i), "clock": int(time.time()) + i} for i in range(3)
    ]
    require("failed: 0;" in send_record(project.port(10051), body, tls)["info"], "legacy forward")
    path = f"/api/v1/logs?hostid={host}&source=legacy&limit=1&offset=1"
    old = project.url("omny-server", 8080)
    actual = request(old, path, project.token)
    require(
        actual == request(project.url("omny-logs", 8080), path, project.token)
        and actual[0] == 200
        and actual[1]["total"] == 3
        and actual[1]["result"][0]["message"] == "1",
        "REST pagination",
    )
    require(request(old, path)[0] == 401, "REST auth")
    require(
        request(project.url("server-secondary", 8080), path, project.token) == actual,
        "second server replica ignored route",
    )

    verify_adapter_failures(project, folder)
    require(request(old, path, project.token)[0] == 503, "REST outage")
    require(
        project.sql("SELECT count(*) FROM vm_logs WHERE source='legacy'") == "1",
        "unexpected local fallback",
    )
    print("Adapter modes, independent ACKs, legacy REST and pagination OK", flush=True)


def verify_adapter_failures(project, folder):
    def check(scenario):
        env = dict(
            os.environ,
            STAGE3_SCENARIO=scenario,
            STAGE2_CERTS=str(folder),
            STAGE2_SERVER_RPC=f"127.0.0.1:{project.port(9090)}",
        )
        run(
            "go",
            "test",
            "-count=1",
            "-run",
            "^TestMixedAdapter$",
            "./verify",
            env=env,
            cwd=ROOT / "OmnyLogs",
        )

    check("size")
    check("malformed")
    require(
        project.logs_sql("SELECT count(*) FROM log_receipts WHERE sample_id='malformed-log'")
        == "0",
        "invalid stream committed prefix",
    )
    check("conflict")
    require(
        project.sql("SELECT count(*) FROM sample_owners WHERE sample_id='conflict-log'") == "0",
        "conflict wrote an ID",
    )
    project.sql("""CREATE FUNCTION fail_metric_fixture() RETURNS trigger LANGUAGE plpgsql AS $$
          BEGIN RAISE EXCEPTION 'fixture metric store unavailable'; END $$;
          CREATE TRIGGER metric_fixture BEFORE INSERT ON ingest_receipts FOR EACH STATEMENT
          EXECUTE FUNCTION fail_metric_fixture()""")
    check("metric-off")
    project.sql(
        "DROP TRIGGER metric_fixture ON ingest_receipts; DROP FUNCTION fail_metric_fixture()"
    )
    project.compose("stop", "omny-logs")
    check("logs-off")


# Last proxy before direct log delivery. Later proxies require logs_address,
# which the adapter under test does not advertise.
ADAPTER_REVISION = "343ae480e0f6f0931f848f24bbf178e2d6cb9446"


def build_adapter_clients(folder, *, legacy_proxy: bool):
    proxy_root = ROOT
    if legacy_proxy:
        proxy_root = folder / "adapter"
        print(f"Building adapter proxy from {ADAPTER_REVISION}", flush=True)
        export_revision(proxy_root, ADAPTER_REVISION, "OmnyProxy", "OmnyProto", "OmnyPkg")
    for service, root in (("agent", ROOT), ("proxy", proxy_root)):
        run(
            "go",
            "build",
            "-o",
            folder / ("omny-" + service),
            "./cmd/omny-" + service,
            cwd=root / ("Omny" + service.title()),
            env=dict(os.environ, GOWORK="off") if root != ROOT else None,
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--legacy-proxy",
        action="store_true",
        help="build the last proxy supporting the historical forwarding adapter (343ae48)",
    )
    args = parser.parse_args()
    name = "omny-logs3-test-" + secrets.token_hex(4)
    with workspace() as folder:
        build_adapter_clients(folder, legacy_proxy=args.legacy_proxy)
        config = logs_model(folder, name)
        server = config["services"]["omny-server"]
        server["image"] = os.getenv("STAND_SERVER_IMAGE", "omny-server:logs-stage3")
        configure_adapter(folder, server)
        replica = copy.deepcopy(server)
        replica["ports"] = ["127.0.0.1::8080"]
        replica_config = folder / "api.yaml"
        replica_config.write_text((folder / "server.yaml").read_text() + "\nrole: api\n")
        for volume in replica["volumes"]:
            if volume["target"] == "/etc/omny/omny-server.yaml":
                volume["source"] = str(replica_config)
        config["services"]["server-secondary"] = replica
        config["services"]["omny-logs"]["image"] = os.getenv("STAND_LOGS_IMAGE", "omny-logs:stage3")
        if os.getenv("STAND_LOGS_IMAGE"):
            config["services"]["logs-migrate"]["image"] = os.environ["STAND_LOGS_IMAGE"]
        with Project(name, folder, config) as project:
            verify(project, folder)


if __name__ == "__main__":
    main()
