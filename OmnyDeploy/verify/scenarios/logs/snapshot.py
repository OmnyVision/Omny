"""IS-33. Disposable databases and identities only."""

import copy
import os
import secrets
import subprocess

from verify.harness.fixtures import identities, logs_model
from verify.harness.gotest import LogsTests
from verify.harness.project import (
    ROOT,
    Project,
    request,
    require,
    until,
    workspace,
)


def upgrade(project):
    project.up("postgres-logs")
    migrations = ROOT / "OmnyLogs/internal/store/migrations"
    sql = "CREATE TABLE logs_schema_version(version integer PRIMARY KEY);\n"
    for n in range(1, 4):
        sql += next(migrations.glob(f"{n:03}_*.sql")).read_text()
        sql += f"\nINSERT INTO logs_schema_version VALUES ({n});\n"
    sql += """INSERT INTO log_hosts VALUES (987654,false,0);
    INSERT INTO vm_logs(hostid,source,clock,message,sample_id) VALUES (987654,'fixture',extract(epoch from now())::bigint,'kept','kept');
    INSERT INTO log_receipts(sample_id,payload_hash,source_address,value_type) VALUES ('kept','x','{}',-1);"""
    origin = project.sql("SELECT installation_id FROM logs_route WHERE singleton")
    sql += f"""INSERT INTO logs_transfer_runs VALUES ('installed','fixture','{origin}');
    UPDATE logs_transfer_gate SET installed_run='installed';
    INSERT INTO logs_transfer_runs VALUES ('other','fixture',gen_random_uuid());"""
    project.compose(
        "exec",
        "-T",
        "postgres-logs",
        "psql",
        "-Xq",
        "-U",
        "logs_migrator",
        "-d",
        "omny_logs",
        "-v",
        "ON_ERROR_STOP=1",
        input=sql,
        text=True,
    )
    project.compose("run", "--rm", "--no-deps", "logs-writer-role")
    project.up("legacy-logs")
    project.compose("stop", "legacy-logs")
    require(
        project.logs_sql("SELECT count(*) FROM vm_logs WHERE sample_id='kept'") == "1",
        "legacy retention",
    )
    for service in ("logs-migrate", "logs-writer-role") * 2:
        project.compose("run", "--rm", "--no-deps", service)
    old = subprocess.run(
        [*project.command, "run", "--rm", "--no-deps", "legacy-logs"],
        check=False,
        capture_output=True,
        text=True,
        timeout=30,
    )
    require(
        old.returncode and "expected schema version 3, found 7" in old.stderr + old.stdout,
        "legacy Logs on schema 7",
    )
    require(
        project.logs_sql("""SELECT max(version) FROM logs_schema_version WHERE
        EXISTS(SELECT FROM vm_logs JOIN log_receipts USING(sample_id) WHERE sample_id='kept')
        AND NOT has_table_privilege('logs_reader','log_claims','SELECT')
        AND NOT has_table_privilege('logs_reader','logs_access','SELECT,UPDATE')
        AND NOT has_table_privilege('logs_reader','logs_access_source','SELECT')
        AND NOT has_table_privilege('logs_writer','logs_transfer_runs','SELECT')
        AND NOT has_table_privilege('logs_writer','logs_transfer_gate','SELECT')
        AND NOT has_table_privilege('logs_writer','logs_access','INSERT,DELETE,TRUNCATE')
        AND (SELECT generation=0 FROM logs_access)""")
        == "7",
        "upgrade",
    )
    require(
        project.logs_sql("SELECT expected_origin FROM logs_access_source") == origin,
        "installed origin",
    )
    for role, query in [
        ("logs_reader", "SELECT * FROM logs_access"),
        ("logs_writer", "DELETE FROM log_claims"),
        ("logs_writer", "UPDATE logs_access SET generation=1"),
    ]:
        project.logs_sql("UPDATE logs_transfer_gate SET paused=true")
        result = subprocess.run(
            [
                *project.command,
                "exec",
                "-T",
                "postgres-logs",
                "psql",
                "-X",
                "-U",
                role,
                "-d",
                "omny_logs",
                "-c",
                query,
            ],
            check=False,
            capture_output=True,
            text=True,
        )
        expected = "permission denied" if role == "logs_reader" else "migration in progress"
        require(result.returncode and expected in result.stderr, role)
    project.logs_sql("UPDATE logs_transfer_gate SET paused=false")
    dsn = project.dsn(logs=True)
    tests = subprocess.run(
        ["go", "test", "-race", "-v", "-count=10", "./internal/snapshot"],
        check=False,
        cwd=ROOT / "OmnyLogs",
        env=dict(os.environ, SNAPSHOT_FIXTURE_DSN=dsn),
        stdout=subprocess.PIPE,
        text=True,
        timeout=180,
    )
    print(tests.stdout, flush=True)
    tests.check_returncode()
    require("--- SKIP:" not in tests.stdout, "skipped snapshot test")
    for case in (
        "TestAccessSnapshotPublishRaceAndRestore",
        "TestAccessSnapshotTransferFence",
        "TestAccessSnapshotTransferWaitsForWriter",
        "TestRestoreRejectsPartialState",
    ):
        require(tests.stdout.count(f"--- PASS: {case} ") == 10, case)


def check(project, folder, phase):
    address = project.address("postgres-logs", 5432)
    writer = f"postgres://logs_writer:{os.environ['LOGS_WRITER_PASSWORD']}@{address}/omny_logs?sslmode=disable"
    control = project.port(9091 if phase in ("separate", "reused", "revoked") else 9090)
    env = dict(
        os.environ,
        STAGE2_CERTS=str(folder),
        SNAPSHOT_PHASE=phase,
        SNAPSHOT_ADDR=f"127.0.0.1:{control}",
        SNAPSHOT_WRITER=writer,
    )
    LogsTests(env).run("./verify", "TestAccessSnapshotAuthorizationAndParity")


def verify_offline(project, folder, host):
    http = project.url("omny-logs", 8080)
    replica = project.url("logs-secondary", 8080)

    def confirmed():
        leases = [request(url, "/metrics")[1]["ingest"]["snapshot"] for url in (http, replica)]
        print("Replica leases", leases, flush=True)
        return all(info["lease"]["trusted"] for info in leases)

    until(confirmed, timeout=45)
    control = project.port(9090)
    project.compose("stop", "omny-server")
    require(request(http, f"/api/v1/logs?hostid={host}", project.token)[0] == 503, "offline read")
    env = dict(
        os.environ,
        STAGE2_CERTS=str(folder),
        SNAPSHOT_OFFLINE=str(control),
        STAGE2_TCP=project.address("omny-logs", 10051),
        STAGE2_LOGS_DSN=project.dsn(logs=True),
    )
    LogsTests(env).run("./verify", "TestControlOutage", "TestSnapshotDoesNotEnableOfflineIO")
    require(
        project.logs_sql("SELECT count(*) FROM vm_logs WHERE sample_id='offline'") == "0",
        "offline write",
    )


def verify_policy_changes(project, folder, host, ids, source, cursor):
    path = folder / "server.yaml"
    first = int(project.logs_sql("SELECT generation FROM logs_access"))
    replacement = ids["agent-b"]
    lines = source.splitlines()
    lines[lines.index("ingest_sources:") + 1] = f'  "{replacement}": [stage1-main]'
    path.write_text("\n".join(lines) + "\nlogs_access_epoch: 2\n")
    project.up("omny-server")
    check(project, folder, "agent-b")
    require(project.sql("SELECT revision FROM logs_catalog_version") == cursor, "host changed")
    require(
        project.logs_sql(
            f"SELECT generation>{first} AND epoch=2 AND revision={cursor} FROM logs_access"
        )
        == "t",
        "revocation",
    )
    print(
        "Server HighWater",
        cursor,
        "Logs generation/epoch/revision",
        project.logs_sql("SELECT generation,epoch,revision FROM logs_access"),
    )
    project.sql(f"UPDATE hosts SET proxyid=88 WHERE hostid={host}")
    project.compose("restart", "omny-server")
    project.up("omny-server")
    check(project, folder, "moved")
    require(
        project.sql("SELECT revision FROM logs_catalog_version") == cursor, "proxyid altered cursor"
    )
    path.write_text(source)
    project.compose("restart", "omny-server")
    project.up("omny-server")
    check(project, folder, "stale")
    tls = source.split("\ntls:\n", 1)[1].split("logs_control_fingerprint:")[0]
    path.write_text(
        source + '\nlogs_access_epoch: 3\nlogs_control_listen: ":9091"\nlogs_tls:\n' + tls
    )
    project.compose("restart", "omny-server")
    project.up("omny-server")
    check(project, folder, "separate")
    project.sql(
        f"DELETE FROM hosts WHERE hostid={host}; INSERT INTO hosts(name) VALUES('stage1-main')"
    )
    check(project, folder, "reused")
    revoked = path.read_text().replace("logs_access_epoch: 3", "logs_access_epoch: 4")
    path.write_text(
        "\n".join(line for line in revoked.splitlines() if ids["proxy"] not in line) + "\n"
    )
    project.compose("restart", "omny-server")
    project.up("omny-server")
    check(project, folder, "revoked")


def main():
    name = "omny-snapshot-" + secrets.token_hex(5)
    with workspace() as folder:
        ids = identities(folder, ("agent-b", "proxy-q"))
        config = logs_model(folder, name, ids)
        services = config["services"]
        for key in ("logs-secondary", "logs-migrate", "omny-logs"):
            services[key]["image"] = os.getenv("STAND_LOGS_IMAGE", "omny-logs:is33")
        services["omny-server"]["image"] = os.getenv("STAND_SERVER_IMAGE", "omny-server:is33")
        services["omny-server"]["ports"].append("127.0.0.1::9091")
        services["legacy-logs"] = copy.deepcopy(services["logs-secondary"])
        services["logs-secondary"]["ports"] = ["127.0.0.1::8080"]
        services["legacy-logs"].update(image="omny-logs:stage4", restart="no", depends_on={})
        path = folder / "server.yaml"
        source = path.read_text().replace(
            "proxy_bindings:\n",
            "proxy_bindings:\n" + f'  "{ids["proxy-q"]}": {{id: 88, name: proxy-q}}\n',
        )
        source += f'  "{ids["proxy-q"]}": [stage1-main, stage1-other]\n'
        path.write_text(source)
        current = services["omny-server"]["image"]
        services["omny-server"]["image"] = "omny-server:logs-stage4"
        with Project(name, folder, config) as project:
            project.up("omny-server", "postgres-logs")
            check(project, folder, "legacy")
            services["omny-server"]["image"] = current
            project.configure(config)
            project.up("omny-server")
            upgrade(project)
            project.bootstrap(secrets.token_hex(16))
            host, _ = project.host_item("stage1-main", "agent.ping", 7)
            other, _ = project.host_item("stage1-other", "agent.ping", 7)
            project.sql(
                f"UPDATE hosts SET proxyid=CASE WHEN hostid={host} THEN 77 ELSE 88 END WHERE hostid IN ({host},{other})"
            )
            project.compose("restart", "omny-server")
            project.up("omny-server")
            cursor = project.sql("SELECT revision FROM logs_catalog_version")
            project.up("omny-logs", "logs-secondary")
            until(
                lambda: project.logs_sql("SELECT generation>0 FROM logs_access") == "t", timeout=35
            )
            check(project, folder, "agent")
            verify_offline(project, folder, host)
            verify_policy_changes(project, folder, host, ids, source, cursor)


if __name__ == "__main__":
    main()
