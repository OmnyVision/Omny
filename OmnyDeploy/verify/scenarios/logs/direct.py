"""Direct agent and proxy delivery with durable replay, without a forwarding adapter."""

import json
import os
import secrets
import sys
import time
from urllib.error import URLError
from urllib.request import Request, urlopen

from verify.harness.clients import free_port, process
from verify.harness.fixtures import logs_model, logs_port
from verify.harness.project import (
    ROOT,
    Project,
    request,
    require,
    run,
    until,
    workspace,
)
from verify.harness.proxy_ack import observe_proxy
from verify.harness.replay import agent_replay, proxy_replay


def ready(address):
    try:
        with urlopen(f"http://{address}/readyz", timeout=2) as reply:
            return reply.status == 200
    except URLError:
        return False


def frontend_pages(project, host):
    project.up("omny-frontend")
    origin = project.url("omny-frontend", 80)
    clock = int(time.time())
    project.logs_sql(f"""INSERT INTO vm_logs(hostid,source,clock,message)
        SELECT {host}, 'page-test', {clock}, n::text FROM generate_series(1,42) AS n""")
    for offset in (0, 20, 40, 0):
        path = f"/api/v1/logs?hostid={host}&source=page-test&limit=20&offset={offset}"
        status, page = request(origin, path, project.token)
        expected = list(range(42 - offset, max(0, 22 - offset), -1))
        require(
            status == 200
            and page["total"] == 42
            and [int(row["message"]) for row in page["result"]] == expected,
            "unstable log page",
        )
    print("Frontend pages 1/2/3/1 with equal timestamps OK", flush=True)


def independent_services(project, folder):
    project.compose("stop", "omny-logs")
    project.connect()
    server_url = project.url("omny-server", 8080)
    verify_report(project, folder, server_url)
    item = verify_trap(project, folder)
    verify_import(project, folder, server_url, item)
    print("OmnyLogs stopped: PDF report, SNMP trap delivery and history import OK", flush=True)


def verify_report(project, folder, server_url):
    report_addr = f"127.0.0.1:{free_port()}"
    with process(folder, "webservice", {"listen": report_addr, "server_url": server_url}):
        until(lambda: ready(report_addr))
        request = Request(
            f"http://{report_addr}/reports/hosts",
            headers={"Authorization": "Bearer " + project.token},
        )
        with urlopen(request, timeout=30) as reply:
            pdf = reply.read()
            require(pdf.startswith(b"%PDF-") and b"%%EOF" in pdf, "incomplete hosts report")


def verify_trap(project, folder):
    hosts = project.request("/hosts")
    host = next(h for h in hosts if h["name"] == "stage1-other")
    item = project.request(
        "/items",
        {
            "hostid": host["hostid"],
            "name": "trap",
            "key": "fixture.trap",
            "type": 2,
            "value_type": 3,
            "delay": "5",
        },
    )["itemid"]
    trap_addr = f"127.0.0.1:{free_port()}"
    health = f"127.0.0.1:{free_port()}"
    cert = folder / "agent"
    oid = "1.3.6.1.4.1.55555.1"
    config = {
        "grpc_listen": f"127.0.0.1:{free_port()}",
        "snmptrap_listen": trap_addr,
        "health_listen": health,
        "traps": {
            "server": f"127.0.0.1:{project.port(10051)}",
            "queue_path": str(folder / "gateway.db"),
            "rules": [
                {
                    "source": "127.0.0.1",
                    "oid": oid,
                    "host": "stage1-other",
                    "key": "fixture.trap",
                    "type": "uint",
                }
            ],
            "tls": {
                "mode": "cert",
                "server_name": "omny-server",
                "ca_file": str(cert / "ca.crt"),
                "cert_file": str(cert / "tls.crt"),
                "key_file": str(cert / "tls.key"),
            },
        },
    }
    with process(folder, "gateway", config):
        until(lambda: ready(health))
        run(
            "snmptrap",
            "-v",
            "2c",
            "-c",
            "public",
            "udp:" + trap_addr,
            "",
            oid,
            oid,
            "u",
            "41",
            env=dict(os.environ, MIBS="", SNMP_PERSISTENT_DIR=str(folder)),
        )
        until(
            lambda: (
                project.sql(f"SELECT count(*) FROM history_uint WHERE itemid={item} AND value=41")
                == "1"
            )
        )

    return item


def verify_import(project, folder, server_url, item):
    # Use a separate source schema so the import cannot read its own destination rows.
    clock = int(time.time()) - 120
    project.sql(f"""CREATE SCHEMA fixture;
        CREATE TABLE fixture.history(itemid bigint, clock bigint, ns int, value float8);
        CREATE TABLE fixture.history_uint(itemid bigint, clock bigint, ns int, value numeric);
        INSERT INTO fixture.history_uint VALUES (1,{clock},3,42)""")
    mapping = folder / "mapping.json"
    mapping.write_text(json.dumps({"items": {"1": item}}))
    postgres_port = project.published_port("postgres", 5432)
    dsn = f"host=127.0.0.1 port={postgres_port} user=omny dbname=omny sslmode=disable search_path=fixture"
    run(
        folder / "omny-migrate",
        "history",
        "--zabbix-dsn",
        dsn,
        "--omny-url",
        server_url,
        "--mapping",
        mapping,
        "--checkpoint",
        folder / "checkpoint.json",
        "--from",
        str(clock),
        "--till",
        str(clock + 1),
        env=dict(os.environ, OMNY_TOKEN=project.token, PGPASSWORD=os.environ["POSTGRES_PASSWORD"]),
    )
    require(
        project.sql(
            f"SELECT count(*) FROM history_uint WHERE itemid={item} AND clock={clock} AND ns=3 AND value=42"
        )
        == "1",
        "history import missing",
    )


def build_clients(folder, clients, mixed, upgrade):
    services_to_build = (
        ("agent", "proxy") if mixed else ("agent", "proxy", "webservice", "gateway", "migrate")
    )
    replacement = folder / "upgrade" if upgrade else None
    if replacement:
        replacement.mkdir()
    for service in services_to_build:
        run(
            "go",
            "build",
            "-o",
            folder / ("omny-" + service),
            "./cmd/omny-" + service,
            cwd=clients / ("Omny" + service.title()),
        )
        if replacement:
            observer = observe_proxy(folder) if service == "proxy" else []
            run(
                "go",
                "build",
                *observer,
                "-o",
                replacement / ("omny-" + service),
                "./cmd/omny-" + service,
                cwd=ROOT / ("Omny" + service.title()),
            )
    return replacement


def direct_model(folder, name, receivers):
    config = logs_model(folder, name)
    agent_port, proxy_port = logs_port(), logs_port()
    while proxy_port == agent_port:
        proxy_port = logs_port()
    agent_address = f"127.0.0.1:{agent_port}"
    services = config["services"]
    services["omny-frontend"]["image"] = os.getenv(
        "STAND_FRONTEND_IMAGE", "omny-frontend:logs-stage1"
    )
    logs = services["omny-logs"]
    logs["environment"]["LOGS_ADAPTER_FINGERPRINT"] = ""
    logs["ports"] = ["127.0.0.1::8080", f"{agent_address}:10051", f"127.0.0.1:{proxy_port}:9090"]
    for service in ("omny-logs", "logs-migrate"):
        services[service]["image"] = os.getenv("STAND_LOGS_IMAGE", "omny-logs:stage4")
    server = services["omny-server"]
    server["image"] = os.getenv("STAND_SERVER_IMAGE", "omny-server:logs-stage5")
    if receivers:
        server["image"], logs["image"] = receivers
        services["logs-migrate"]["image"] = logs["image"]
    server["healthcheck"]["start_period"] = "60s"
    server["ports"].append("127.0.0.1::10051")
    path = folder / "server.yaml"
    source = path.read_text().replace(
        "name: stage2-proxy}", f'name: stage2-proxy, logs_address: "127.0.0.1:{proxy_port}"}}'
    )
    path.write_text(
        source + f'\nagent_logs_addresses:\n  stage1-other: "{agent_address}"\n'
        "agent_tls:\n  accept:\n    mode: cert\n    cert_file: /etc/omny/tls/tls.crt\n"
        "    key_file: /etc/omny/tls/tls.key\n    ca_file: /etc/omny/tls/ca.crt\n"
    )
    return config, agent_address


def verify_delivery(clients=ROOT, receivers=None, upgrade=False, after_replay=None):
    name = "omny-direct-" + secrets.token_hex(4)
    with workspace() as folder:
        mixed = clients != ROOT or receivers is not None
        replacement = build_clients(folder, clients, mixed, upgrade)
        config, agent_address = direct_model(folder, name, receivers)
        with Project(name, folder, config) as project:
            project.up("omny-server")
            project.bootstrap(secrets.token_hex(16))
            host, _ = project.host_item("stage1-main", "stage1-metric", 7)
            project.host_item("stage1-other", "agent.ping", 7)
            project.sql(f"UPDATE hosts SET proxyid=77 WHERE hostid={host}")
            project.compose("restart", "omny-server")
            project.up("omny-server", "omny-logs")
            project.sql("UPDATE logs_route SET mode='paused'")
            agent_replay(project, folder, agent_address, replacement)
            proxy_replay(
                project,
                folder,
                outage_host_id=None if receivers else host,
                replacement=replacement,
                check_ownership=upgrade,
            )
            if after_replay:
                after_replay(project, folder, config)
            if mixed:
                return
            require(
                project.sql("SELECT to_regclass('public.vm_logs') IS NULL") == "t",
                "legacy log write",
            )
            frontend_pages(project, host)
            # Keep the separate CA, DBs and process environment of the outage tests isolated.
            run(sys.executable, "-m", "verify.scenarios.logs.autonomy", timeout=720)
            independent_services(project, folder)


if __name__ == "__main__":
    verify_delivery()
