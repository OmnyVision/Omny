"""Verify log reads, pagination and frontend behavior during a Logs outage."""

import base64
import hashlib
import hmac
import json
import os
import secrets
import subprocess
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from urllib.error import URLError
from urllib.request import urlopen

from verify.harness.clients import free_port, verify_browser
from verify.harness.project import (
    DEPLOY,
    Project,
    output,
    request,
    require,
    until,
    workspace,
)

FRONT = DEPLOY.parent / "OmnyFrontend"


def expired():
    def enc(raw):
        return base64.urlsafe_b64encode(raw).decode().rstrip("=")

    data = enc(b'{"alg":"HS256","typ":"JWT"}') + "." + enc(b'{"exp":1}')
    sig = hmac.new(os.environ["JWT_SECRET"].encode(), data.encode(), hashlib.sha256)
    return data + "." + enc(sig.digest())


def verify_snapshot(project, origin, host):
    # Stall the first filtered SELECT after its snapshot was taken. Commit a new
    # matching row while it waits. Page and count must both see the old row set.
    query = f"/api/v1/logs?hostid={host}&source=snapshot"
    project.logs_sql(f"""INSERT INTO vm_logs(hostid,source,clock,message) VALUES ({host},'snapshot',1,'before');
        ALTER TABLE vm_logs RENAME TO snapshot_fixture;
        CREATE FUNCTION stage1_barrier() RETURNS boolean VOLATILE LANGUAGE plpgsql AS
        $$BEGIN PERFORM pg_advisory_xact_lock_shared(284712); RETURN true; END$$;
        CREATE VIEW vm_logs AS SELECT * FROM snapshot_fixture WHERE stage1_barrier();
        GRANT SELECT ON vm_logs TO logs_reader;""")
    # Keep one psql session alive until the waiting query is visible in pg_locks.
    with subprocess.Popen(
        [
            *project.command,
            "exec",
            "-T",
            "postgres-logs",
            "psql",
            "-XqAt",
            "-U",
            "postgres",
            "-d",
            "omny_logs",
        ],
        text=True,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
    ) as blocker:
        blocker.stdin.write("SELECT pg_advisory_lock(284712);\n\\echo locked\n")
        blocker.stdin.flush()
        while True:
            line = blocker.stdout.readline()
            if not line:
                raise RuntimeError("advisory lock session closed")
            if line.strip() == "locked":
                break
        with ThreadPoolExecutor() as pool:
            pending = pool.submit(request, origin, query, project.token)
            try:
                until(
                    lambda: (
                        project.logs_sql(
                            "SELECT count(*) FROM pg_locks WHERE objid=284712 AND NOT granted"
                        )
                        != "0"
                    ),
                    5,
                )
                project.logs_sql(
                    f"INSERT INTO snapshot_fixture(hostid,source,clock,message) VALUES ({host},'snapshot',2,'during')"
                )
            finally:
                blocker.stdin.close()
            status, page = pending.result()
    require(
        status == 200
        and page["total"] == 1
        and len(page["result"]) == 1
        and page["result"][0]["message"] == "before",
        "inconsistent single HTTP snapshot",
    )
    project.logs_sql(
        "DROP VIEW vm_logs; ALTER TABLE snapshot_fixture RENAME TO vm_logs; DROP FUNCTION stage1_barrier()"
    )
    require(
        request(origin, query, project.token)[1]["total"] == 2,
        "next request should see committed insert",
    )


def verify(project, password):
    project.up("omny-server", "omny-frontend")
    project.bootstrap(password)
    host, _ = project.host_item("stage1-main", "stage1-metric", 7)
    other, _ = project.host_item("stage1-other", "other-metric", 7)
    clock = int(time.time())
    fixture = f"""INSERT INTO vm_logs(hostid,source,clock,ns,severity,message)
      SELECT {host},'syslog',{clock},CASE WHEN i=42 THEN 1 ELSE 0 END,'INFO','event-'||i
      FROM generate_series(1,42) i ORDER BY i;
      INSERT INTO vm_logs(hostid,source,clock,message) VALUES
      ({host},'auth',{clock + 1},'auth-only'),({other},'auth',{clock},'other-host-only');"""
    project.sql(fixture)
    server = project.url("omny-server", 8080)
    cases = [
        ("?hostid=" + str(host) + s, project.token)
        for s in (
            "",
            "&source=syslog",
            "&source=syslog&offset=20",
            "&source=syslog&offset=40",
            "&offset=60",
            "&source=absent",
            "&limit=100&offset=-1",
            "&limit=bad&from=no",
            f"&from={clock}&till={clock}",
            f"&till={clock - 1}",
            "&limit=1",
        )
    ]
    cases += [
        ("", project.token),
        ("?hostid=0", project.token),
        ("?hostid=x", project.token),
        ("", ""),
        ("", "invalid"),
        ("", expired()),
    ]
    paths = [("/api/v1/logs" + query, token) for query, token in cases]
    baseline = [request(server, path, token) for path, token in paths]
    require(
        baseline[1][1]["total"] == 42
        and baseline[1][1]["result"][0]["message"] == "event-42"
        and "ns" not in baseline[1][1]["result"][1],
        "baseline fields",
    )
    require(baseline[4] == (200, {"result": None, "total": 43}), "baseline empty page")
    print("legacy API baseline captured", flush=True)

    project.up("omny-logs")
    project.compose("run", "--rm", "--no-deps", "logs-migrate")
    project.logs_sql(f"INSERT INTO log_hosts(hostid) VALUES ({host}),({other});" + fixture)
    project.compose("restart", "omny-logs")
    logs = project.url("omny-logs", 8080)

    def ready():
        try:
            return request(logs, "/readyz")[0] == 200
        except (URLError, ConnectionError):
            return False

    until(ready)
    require(
        [request(logs, path, token) for path, token in paths] == baseline,
        "old/new HTTP contract differs",
    )
    require(
        project.logs_sql("SELECT has_table_privilege('logs_reader','vm_logs','INSERT')") == "f",
        "reader can write",
    )
    verify_snapshot(project, logs, host)
    project.logs_sql("DELETE FROM vm_logs WHERE source='snapshot'")
    project.logs_sql("INSERT INTO logs_schema_version VALUES(99)")
    require(request(logs, "/readyz")[0] == 503, "unsupported schema was ready")
    require(
        request(logs, paths[0][0], project.token)[0] >= 500, "query accepted unsupported schema"
    )
    project.logs_sql("DELETE FROM logs_schema_version WHERE version=99")
    require(ready(), "schema readiness recovery")
    # Distinguish the two databases after contract parity has been checked.
    project.sql("UPDATE vm_logs SET message='only-in-old-db'")
    print("contract, migration replay, restart, permissions, schema and snapshot OK", flush=True)

    verify_frontends(project, server, logs, host, other, password)


def verify_frontends(project, server, logs, host, other, password):
    vite_port = free_port()
    vite_origin = f"http://127.0.0.1:{vite_port}"
    vite_env = dict(os.environ, OMNY_SERVER_ORIGIN=server, OMNY_LOGS_ORIGIN=logs)
    cmd = [
        str(FRONT / "node_modules/.bin/vite"),
        "--host",
        "127.0.0.1",
        "--port",
        str(vite_port),
        "--strictPort",
    ]
    with subprocess.Popen(cmd, cwd=FRONT, env=vite_env) as vite:
        try:

            def vite_ready():
                try:
                    return urlopen(vite_origin, timeout=1).status == 200
                except (URLError, ConnectionError):
                    if vite.poll() is not None:
                        raise RuntimeError("Vite exited")
                    return False

            until(vite_ready)
            origins = (project.url("omny-frontend", 80), vite_origin)
            for mode in ("healthy", "outage"):
                if mode == "outage":
                    project.compose("stop", "omny-logs")
                for origin in origins:
                    verify_browser(origin, host, password, other_host=other, mode=mode)
        finally:
            vite.terminate()


def main():
    name = "omny-logs-test-" + secrets.token_hex(4)
    with workspace() as folder:
        for var in [
            "JWT_SECRET",
            "POSTGRES_PASSWORD",
            "LOGS_ADMIN_PASSWORD",
            "LOGS_READER_PASSWORD",
            "LOGS_MIGRATOR_PASSWORD",
        ]:
            os.environ[var] = secrets.token_hex(24)
        os.environ.update(POSTGRES_USER="omny", POSTGRES_DB="omny")
        model = json.loads(
            output(
                "docker",
                "compose",
                "-p",
                name,
                "-f",
                str(DEPLOY / "docker-compose.yml"),
                "-f",
                str(DEPLOY / "docker-compose.logs.yml"),
                "config",
                "--format",
                "json",
            )
        )
        services = model["services"]
        for key in list(services):
            if key not in (
                "omny-logs",
                "logs-migrate",
                "postgres-logs",
                "omny-server",
                "omny-frontend",
                "postgres",
                "nats",
            ):
                del services[key]
        for service in services.values():
            service.pop("container_name", None)
            service.pop("ports", None)
        for service, target in [("omny-server", 8080), ("omny-logs", 8080), ("omny-frontend", 80)]:
            services[service]["ports"] = [f"127.0.0.1::{target}"]
        services["omny-server"]["image"] = os.getenv(
            "STAND_SERVER_IMAGE", "omny-server:logs-stage1"
        )
        for component in ("omny-logs", "logs-migrate"):
            services[component]["image"] = os.getenv("STAND_LOGS_IMAGE", "omny-logs:stage1")
        services["omny-frontend"]["image"] = "omny-frontend:logs-stage1"
        with Project(name, Path(folder), model) as project:
            try:
                verify(project, secrets.token_hex(16))
            except Exception:
                tail = output(
                    *project.command,
                    "logs",
                    "--tail=12",
                    "omny-server",
                    "omny-logs",
                    "logs-migrate",
                )
                for key in (
                    "JWT_SECRET",
                    "POSTGRES_PASSWORD",
                    "LOGS_ADMIN_PASSWORD",
                    "LOGS_READER_PASSWORD",
                    "LOGS_MIGRATOR_PASSWORD",
                ):
                    tail = tail.replace(os.environ[key], "[redacted]")
                print(tail, flush=True)
                raise


if __name__ == "__main__":
    main()
