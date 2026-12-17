"""Rehearse the transfer against disposable TimescaleDB and PostgreSQL volumes."""

import json
import os
import secrets
import ssl
import time
from pathlib import Path

from backup.logs_pair import backup, restore
from verify.harness.clients import send_record, verify_browser
from verify.harness.fixtures import configure_adapter, logs_model
from verify.harness.project import (
    ROOT,
    Project,
    request,
    require,
    run,
    until,
    workspace,
)
from verify.harness.transfer import TransferTool


def verify_resumable_copy(project, transfer):
    start = time.monotonic()
    with transfer.snapshot() as token:
        args = ["-snapshot", token, "-run-id", "fixture", "-page-size", "200"]
        stats = json.loads(transfer.run("inventory", "-snapshot", token))
        require(
            stats["Logs"] == 1001
            and stats["ReceiptsWithoutPayload"] == 1
            and stats["Anonymous"] == 1,
            "inventory",
        )
        project.logs_sql("""CREATE FUNCTION fail_import() RETURNS trigger LANGUAGE plpgsql AS $$
          BEGIN IF NEW.logid>400 THEN RAISE EXCEPTION 'fixture failure'; END IF; RETURN NEW; END $$;
          CREATE TRIGGER fail_import BEFORE INSERT ON vm_logs FOR EACH ROW EXECUTE FUNCTION fail_import()""")
        transfer.run("copy", *args, expected=1)
        transfer.run("rollback-verify", expected=1)
        require(project.logs_sql("SELECT count(*) FROM vm_logs") == "400", "checkpoint not durable")
        project.logs_sql("DROP TRIGGER fail_import ON vm_logs; DROP FUNCTION fail_import()")
        with transfer.snapshot() as other:
            transfer.run("copy", "-snapshot", other, "-run-id", "fixture", expected=1)
        copy_start = time.monotonic()
        transfer.run("copy", *args)
        copy_seconds = time.monotonic() - copy_start
        verify_start = time.monotonic()
        transfer.run("verify", *args)
        verify_seconds = time.monotonic() - verify_start
        project.logs_sql("UPDATE vm_logs SET message='wrong' WHERE logid=1")
        transfer.run("verify", *args, expected=1)
        project.logs_sql(
            "UPDATE vm_logs SET message='quote '' and newline'||chr(10)||1 WHERE logid=1"
        )
        transfer.run("verify", *args)
    elapsed = time.monotonic() - start
    require(
        project.logs_sql("SELECT last_value FROM vm_logs_logid_seq") == "1100",
        "sequence source watermark",
    )
    return stats, elapsed, copy_seconds, verify_seconds


def verify_rollback(project, transfer):
    project.logs_sql("DELETE FROM vm_logs WHERE sample_id='row-1'")
    transfer.pause()
    project.compose("stop", "omny-logs")
    origin = project.sql("SELECT installation_id FROM logs_route WHERE singleton")
    project.logs_sql(
        "UPDATE logs_transfer_runs SET origin=gen_random_uuid() WHERE run_id='fixture'"
    )
    transfer.run("rollback-verify", expected=1)
    project.logs_sql(f"UPDATE logs_transfer_runs SET origin='{origin}' WHERE run_id='fixture'")
    rollback_start = time.monotonic()
    transfer.run("rollback-verify")
    require(
        project.sql("SELECT count(*) FROM vm_logs WHERE sample_id='row-1'") == "1",
        "dry run modified original",
    )
    transfer.run("rollback-apply")
    require(
        project.sql("SELECT count(*) FROM vm_logs WHERE sample_id='row-1'") == "0",
        "expired payload revived",
    )
    require(
        project.sql("SELECT count(*) FROM ingest_receipts WHERE sample_id='row-1'") == "1",
        "expired receipt lost",
    )
    require(
        project.sql("SELECT message FROM vm_logs WHERE logid=1101") == "после переноса",
        "new log missing after rollback",
    )
    rollback_seconds = time.monotonic() - rollback_start
    return rollback_seconds


def verify_restore(project, folder, config):
    backup_start = time.monotonic()
    pair = folder / "pair"
    backup(project.command, pair)
    backup_seconds = time.monotonic() - backup_start
    restore_start = time.monotonic()
    restored_name = project.name + "-restore"
    with Project(
        restored_name, folder, json.loads(json.dumps(config).replace(project.name, restored_name))
    ) as target:
        restore(target.command, pair)
        target.up("postgres", "postgres-logs")
        restore_seconds = time.monotonic() - restore_start
        require(target.sql("SELECT mode FROM logs_route") == "paused", "backup route")
        require(
            target.sql("SELECT count(*) FROM ingest_receipts WHERE value_type=-1") == "1002",
            "restored receipts",
        )
        require(target.logs_sql("SELECT max(logid) FROM vm_logs") == "1101", "restored second DB")
        require(
            target.logs_sql("SELECT paused FROM logs_transfer_gate") == "t",
            "restored destination gate",
        )
    return pair, backup_seconds, restore_seconds


def benchmark_queries(project, host):
    report = {}
    for mode in ("local", "forward"):
        project.sql(f"UPDATE logs_route SET mode='{mode}',hold_host_deletes=false")
        if mode == "forward":
            project.logs_sql("UPDATE logs_transfer_gate SET paused=false")
            project.up("omny-logs")
        service, user, database = (
            ("postgres", "omny", "omny")
            if mode == "local"
            else ("postgres-logs", "postgres", "omny_logs")
        )
        sql = Path(__file__).with_name("query_benchmark.sql").read_text()
        query = project.compose(
            "exec",
            "-T",
            service,
            "psql",
            "-XqAt",
            "-v",
            "ON_ERROR_STOP=1",
            "-v",
            f"hostid={host}",
            "-v",
            "page_offset=800",
            "-U",
            user,
            "-d",
            database,
            input=sql,
            capture_output=True,
            text=True,
        )
        report[mode] = {"sql": json.loads(query.stdout)}
    return report


def verify_empty_transfer(project, transfer):
    transfer.pause()
    project.sql("""DO $$ BEGIN BEGIN DELETE FROM hosts WHERE false;
        RAISE EXCEPTION 'missing host deletion barrier'; EXCEPTION WHEN SQLSTATE '55000' THEN NULL; END; END $$""")
    project.logs_sql("""SET ROLE logs_writer; DO $$ BEGIN BEGIN DELETE FROM vm_logs WHERE false;
        RAISE EXCEPTION 'missing destination barrier'; EXCEPTION WHEN SQLSTATE '55000' THEN NULL; END; END $$""")
    with transfer.snapshot() as token:
        transfer.run("copy", "-snapshot", token, "-run-id", "empty")
        transfer.run("verify", "-snapshot", token, "-run-id", "empty")
        require(
            project.logs_sql("SELECT is_called FROM vm_logs_logid_seq") == "f",
            "empty sequence advanced",
        )
    project.sql("UPDATE logs_route SET mode='local',hold_host_deletes=false,retention_enabled=true")


def seed_legacy_logs(project, host, transfer, send):
    replay = {
        "sample_id": "row-1000",
        "source": "omny-load",
        "clock": int(time.time()),
        "message": "migrated real ID",
    }
    project.sql(f"""INSERT INTO ingest_receipts(sample_id,payload_hash,source_address,value_type)
        SELECT 'row-'||i,decode(md5(i::text),'hex'),jsonb_build_object('HostID',{host}),-1 FROM generate_series(1,1001)i WHERE i<>1000;
        INSERT INTO vm_logs(hostid,source,clock,message,sample_id)
        SELECT {host},'omny-load',extract(epoch FROM now())::bigint,'quote '' and newline'||chr(10)||i,'row-'||i FROM generate_series(1,999)i""")
    send("log data", replay)
    project.sql(f"""
        INSERT INTO vm_logs(hostid,source,clock,message) VALUES ({host},'legacy',20,'без ID');
        SELECT setval('vm_logs_logid_seq',1100,true)""")
    # Emulate rollback before the first forwarded write.
    transfer.pause()
    project.sql("UPDATE logs_route SET mode='local',hold_host_deletes=false,retention_enabled=true")
    require(project.sql("SELECT count(*) FROM vm_logs") == "1001", "rollback before cutover")
    transfer.pause()
    send(
        "agent data",
        {
            "sample_id": "metric-during-pause",
            "clock": int(time.time()),
            "key": "stage1-metric",
            "value": "4",
        },
    )
    return replay


def verify_cutover(project, host, replay, send):
    project.up("omny-logs")
    path = f"/api/v1/logs?hostid={host}&source=omny-load&limit=20&offset=800"
    old_page = request(project.url("omny-server", 8080), path, project.token)
    require(
        old_page[0] == 200
        and old_page == request(project.url("omny-logs", 8080), path, project.token),
        "migrated API differs",
    )
    project.logs_sql("UPDATE logs_transfer_gate SET paused=false")
    project.sql("UPDATE logs_route SET mode='forward'")
    send("log data", replay)
    require(
        project.logs_sql("SELECT count(*) FROM vm_logs WHERE sample_id='row-1000'") == "1",
        "migrated ID duplicated",
    )
    send(
        "log data",
        {
            "sample_id": "new-after-copy",
            "source": "control",
            "clock": int(time.time()),
            "message": "после переноса",
        },
    )
    require(
        project.logs_sql("SELECT logid FROM vm_logs WHERE sample_id='new-after-copy'") == "1101",
        "first post-copy insert",
    )
    require(
        project.sql("SELECT count(*) FROM vm_logs WHERE sample_id='new-after-copy'") == "0",
        "unexpected legacy write",
    )


class AdapterClient:
    """Trapper client with strict ACK checks for the forwarding adapter."""

    def __init__(self, project, folder):
        self.project = project
        self.tls = ssl.create_default_context(cafile=str(folder / "agent/ca.crt"))
        self.tls.load_cert_chain(folder / "agent/tls.crt", folder / "agent/tls.key")

    def submit(self, kind, row):
        payload = {
            "request": kind,
            "host": "stage1-main",
            "batch_id": row["sample_id"],
            "data": [row],
        }
        return send_record(self.project.port(10051), payload, self.tls)

    def send(self, kind, row):
        ack = self.submit(kind, row)
        self.require_stored(row, ack)

    @staticmethod
    def require_stored(row, ack):
        require(ack["results"] == [{"sample_id": row["sample_id"], "status": "stored"}], str(ack))

    def send_after_restart(self, kind, row):
        # The Logs health check can pass before the Server reconnects its RPC channel.
        # Only the browser fixture may wait for that channel, reusing the original ID.
        def delivered():
            ack = self.submit(kind, row)
            retry = {"sample_id": row["sample_id"], "status": "retry", "reason": "logs_unavailable"}
            if ack.get("batch_id") == row["sample_id"] and ack.get("results") == [retry]:
                return False
            self.require_stored(row, ack)
            return True

        until(delivered, 30, description="adapter still reports logs_unavailable after restart")


def rehearse(project, folder, config):
    project.up("omny-server", "postgres-logs")
    for job in ("logs-migrate", "logs-writer-role"):
        project.compose("run", "--rm", "--no-deps", "-T", job)
    password = secrets.token_hex(16)
    project.bootstrap(password)
    host, _ = project.host_item("stage1-main", "stage1-metric", 7)
    transfer = TransferTool(project, folder)
    verify_empty_transfer(project, transfer)
    sender = AdapterClient(project, folder)
    replay = seed_legacy_logs(project, host, transfer, sender.send)
    stats, elapsed, copy_seconds, verify_seconds = verify_resumable_copy(project, transfer)
    verify_cutover(project, host, replay, sender.send)
    rollback_seconds = verify_rollback(project, transfer)
    pair, backup_seconds, restore_seconds = verify_restore(project, folder, config)
    report = benchmark_queries(project, host)
    sender.send_after_restart(
        "log data",
        {
            "sample_id": "ui-after-transfer",
            "source": "control",
            "clock": int(time.time()),
            "message": "journal after transfer",
        },
    )
    require(
        project.logs_sql("SELECT count(*) FROM vm_logs WHERE sample_id='ui-after-transfer'") == "1",
        "post-restart UI fixture missing or duplicated",
    )
    project.up("omny-frontend")
    verify_browser(project.url("omny-frontend", 80), host, password, mode="transfer", timeout=120)
    print(json.dumps(report), flush=True)
    print(
        json.dumps(
            {
                "inventory": stats,
                "rehearsal_seconds": round(elapsed, 2),
                "resume_copy_seconds": round(copy_seconds, 3),
                "verify_seconds": round(verify_seconds, 3),
                "rollback_seconds": round(rollback_seconds, 2),
                "backup_seconds": round(backup_seconds, 2),
                "restore_seconds": round(restore_seconds, 2),
                "archive_bytes": sum(f.stat().st_size for f in pair.glob("*.tar")),
                "first_logid": 1101,
            }
        ),
        flush=True,
    )


def main():
    name = "omny-logs4-test-" + secrets.token_hex(4)
    with workspace() as folder:
        config = logs_model(folder, name)
        env = dict(
            os.environ,
            OMNY_LOGS_IMAGE="omny-logs:stage4",
            OMNY_SERVER_IMAGE="omny-server:logs-stage4",
            OMNY_FRONTEND_IMAGE="omny-frontend:logs-stage1",
        )
        prod = run(
            "docker",
            "compose",
            "-f",
            "docker-compose.prod.yml",
            "-f",
            "docker-compose.prod-logs.yml",
            "config",
            "--format",
            "json",
            cwd=ROOT / "OmnyDeploy",
            env=env,
            capture_output=True,
            text=True,
        )
        rendered = json.loads(prod.stdout)["services"]
        require(
            set(rendered["postgres-logs"]["networks"]) == {"logs-storage"}
            and rendered["omny-frontend"]["environment"]["OMNY_LOGS_ADDRESS"] == "omny-logs:8080",
            "production wiring",
        )
        services = config["services"]
        services["omny-server"]["image"] = os.getenv(
            "STAND_SERVER_IMAGE", "omny-server:logs-stage4"
        )
        services["omny-frontend"]["image"] = os.getenv(
            "STAND_FRONTEND_IMAGE", "omny-frontend:logs-stage1"
        )
        for service in ("omny-logs", "logs-migrate", "logs-secondary"):
            services[service]["image"] = os.getenv("STAND_LOGS_IMAGE", "omny-logs:stage4")
        configure_adapter(folder, services["omny-server"])
        with Project(name, folder, config) as project:
            try:
                rehearse(project, folder, config)
            except Exception:
                project.compose("logs", "--tail", "20", "omny-server", "omny-logs")
                raise


if __name__ == "__main__":
    main()
