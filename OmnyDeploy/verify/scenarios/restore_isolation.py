"""Rehearse the shipped physical restore while both source databases stay online."""

import contextlib
import hashlib
import json
import os
import re
import secrets
import select
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from backup.restore_plan import KEYS, OWNER, PGDATA, PROJECT, inspect, label, plan, render, run
from verify.harness.project import verify_after
from verify.scenarios import backup_failures

DEPLOY = Path(__file__).resolve().parents[2]
FILES = ("docker-compose.prod.yml", "docker-compose.prod-logs.yml", "docker-compose.restore.yml")
ROLES = {"postgres": ("omny", "omny", "main"), "postgres-logs": ("postgres", "omny_logs", "logs")}
FIXTURES = {
    "postgres": """BEGIN;
CREATE TABLE logs_route(singleton boolean PRIMARY KEY, mode text, hold_host_deletes boolean,
                        retention_enabled boolean, installation_id uuid);
INSERT INTO logs_route VALUES (true,'paused',true,false,gen_random_uuid());
CREATE TABLE logs_catalog_version(singleton boolean PRIMARY KEY,revision bigint);
INSERT INTO logs_catalog_version VALUES (true,17);
CREATE TABLE schema_migrations(version bigint);
INSERT INTO schema_migrations VALUES (34);
CREATE TABLE vm_logs(logid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, message text);
INSERT INTO vm_logs(message) VALUES (:'marker');
CREATE TABLE ingest_receipts(sample_id text PRIMARY KEY,value_type integer);
INSERT INTO ingest_receipts VALUES (:'marker',-1);
COMMIT;
""",
    "postgres-logs": """BEGIN;
CREATE TABLE logs_transfer_gate(singleton boolean PRIMARY KEY,paused boolean,
                               installed_run text,transfer_epoch bigint);
INSERT INTO logs_transfer_gate VALUES (true,true,'fixture',4);
CREATE TABLE logs_sync(singleton boolean PRIMARY KEY,revision bigint);
INSERT INTO logs_sync VALUES (true,17);
CREATE TABLE logs_schema_version(version bigint);
INSERT INTO logs_schema_version VALUES (3);
CREATE TABLE vm_logs(logid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,message text);
INSERT INTO vm_logs(message) VALUES (:'marker');
CREATE TABLE log_receipts(sample_id text PRIMARY KEY);
INSERT INTO log_receipts VALUES (:'marker');
COMMIT;
""",
}


def require(test, reason):
    if not test:
        raise RuntimeError(reason)


def prepare(folder):
    for file in (
        *FILES,
        "docker-compose.logs.yml",
        "docker-compose.logs-ingest.yml",
        "logs-writer-role.sql",
    ):
        shutil.copy2(DEPLOY / file, folder / file)
    for name in ("init", "init-logs"):
        shutil.copytree(DEPLOY / name, folder / name)
    for key in (
        "POSTGRES_PASSWORD",
        "JWT_SECRET",
        "LOGS_ADMIN_PASSWORD",
        "LOGS_MIGRATOR_PASSWORD",
        "LOGS_READER_PASSWORD",
        "LOGS_WRITER_PASSWORD",
    ):
        os.environ[key] = secrets.token_hex(24)
    for name in ("SERVER", "LOGS", "FRONTEND", "AGENT", "PROXY"):
        os.environ[f"OMNY_{name}_IMAGE"] = f"omny-{name.lower()}:0.2.1"
    (folder / "test.yaml").write_text("{}")
    os.environ.update(
        COMPOSE_DISABLE_ENV_FILE="1",
        POSTGRES_USER="omny",
        POSTGRES_DB="omny",
        LOGS_SERVER_CONFIG=str(folder / "test.yaml"),
        LOGS_SERVER_TLS_DIR=str(folder),
        LOGS_TLS_DIR=str(folder),
    )


def check_delivery(folder):
    for name in ("docker-compose.yml", "docker-compose.logs-autonomy.yml"):
        shutil.copy2(DEPLOY / name, folder / name)
    build = ("docker-compose.yml", "docker-compose.logs.yml")
    ingest = (*build, "docker-compose.logs-ingest.yml")
    for files, count in (
        (FILES[:2], 10),
        (build, 14),
        (ingest, 16),
        ((*ingest, "docker-compose.logs-autonomy.yml"), 16),
    ):

        def load(project, paths):
            prefix = ["docker", "compose", "-p", project]
            for file in paths:
                prefix.extend(["-f", str(folder / file)])
            return json.loads(run([*prefix, "config", "--format", "json"], "delivery config"))

        a, b = "checksource", "checktarget"
        source = load(a, files)
        target = load(b, (*files, FILES[-1]))
        plans = plan(source), plan(target)
        require(len(plans[0].ports) == count and not plans[1].ports, "incorrect publications")
        require(not any(s.get("ports") for s in target["services"].values()), "dynamic publication")
        require(
            plans[0].volumes.isdisjoint(plans[1].volumes)
            and plans[0].networks.isdisjoint(plans[1].networks),
            "shared project resource",
        )
        require(source["services"].keys() == target["services"].keys(), "service drift")
        for key, service in source["services"].items():
            other = target["services"][key]
            for attr in ("image", "networks", "volumes", "healthcheck", "depends_on", "command"):
                require(service.get(attr) == other.get(attr), f"{key} changed {attr}")
        services = source["services"]
        agent = services["omny-agent"]
        require(not agent.get("ports"), "agent ports published")
        require(set(agent["networks"]) == {"monitoring"}, "agent network")
        require("omny-self" in agent["networks"]["monitoring"]["aliases"], "missing DNS alias")
        require("http://localhost:10055/readyz" in agent["healthcheck"]["test"], "agent readiness")
        require(
            any(
                v.get("source") == "agent-data" and v["target"] == "/var/lib/omny-agent"
                for v in agent["volumes"]
            ),
            "agent queue mount",
        )
        peers = {k for k, v in services.items() if "monitoring" in v["networks"]}
        require(peers == {"omny-agent", "omny-server", "omny-proxy", "omny-logs"}, "agent peers")
        for peer in peers - {"omny-agent"}:
            require("default" in services[peer]["networks"], f"{peer} missing default")
        print("config", files, count, "-> 0", flush=True)


class Stack:
    def __init__(self, folder, name, source=False):
        self.name = name
        self.files = [str(folder / f) for f in (FILES[:2] if source else FILES)]
        self.compose = ["docker", "compose", "-p", name]
        for file in self.files:
            self.compose.extend(["-f", file])
        self.plan = render(self.compose)
        self.model = json.loads(run([*self.compose, "config", "--format", "json"], "render"))
        require(
            source or not any(s.get("ports") for s in self.model["services"].values()),
            "published destination",
        )
        for db in self.plan.databases:
            require(not self.model["services"][db.service].get("ports"), "published database")
        self.volumes = {db.volume for db in self.plan.databases}

    def pair(self, action, folder, extra=None):
        args = [sys.executable, str(DEPLOY / "backup/logs_pair.py"), action, "--project", self.name]
        for file in self.files + ([str(extra)] if extra else []):
            args.extend(["--compose", file])
        return [*args, "--directory", str(folder)]

    def up(self, recreate=False):
        flags = ["--force-recreate"] if recreate else []
        run(
            [
                *self.compose,
                "up",
                "-d",
                *flags,
                "--no-build",
                "--no-deps",
                "--wait",
                "--wait-timeout",
                "150",
                *KEYS,
            ],
            "database startup",
            timeout=190,
        )

    def sql(self, service, query, marker=""):
        user, db, _ = ROLES[service]
        args = [
            *self.compose,
            "exec",
            "-T",
            service,
            "psql",
            "-XqAt",
            "-v",
            "ON_ERROR_STOP=1",
            "-U",
            user,
            "-d",
            db,
            "-v",
            f"marker={marker}",
        ]
        result = subprocess.run(
            args, check=False, input=query, text=True, capture_output=True, timeout=30
        )
        require(not result.returncode, f"{self.name}/{service}: SQL failed")
        return result.stdout.strip()

    def resources(self):
        found = {}
        for kind, names in (
            ("container", self.plan.names),
            ("network", self.plan.networks),
            ("volume", self.plan.volumes),
        ):
            cmd = [
                "docker",
                kind,
                "ls",
                *(["-a"] if kind == "container" else []),
                "--format",
                "{{.Names}}" if kind == "container" else "{{.Name}}",
            ]
            all_names = set(run(cmd, "list resources").splitlines())
            ours = set(
                run([*cmd, "--filter", f"label={PROJECT}={self.name}"], "list project").splitlines()
            )
            require(
                ours == all_names.intersection(names),
                f"{self.name}: unexpected {kind} ownership {sorted(ours | all_names.intersection(names))}",
            )
            found[kind] = ours
        return found

    def snapshot(self):
        fields = [
            ".Id",
            label(".Config.Labels", PROJECT),
            label(".Config.Labels", "com.docker.compose.service"),
            ".State.StartedAt",
            ".RestartCount",
            ".State.Health.Status",
            ".State.Running",
            ".Mounts",
            ".NetworkSettings.Networks",
            ".NetworkSettings.Ports",
        ]
        result = {}
        for db in self.plan.databases:
            service = db.service
            cid = run([*self.compose, "ps", "-q", service], "lookup database")
            require(bool(cid), f"missing {service}")
            (row,) = inspect("container", [cid], fields)
            ident, owner, key, started, restarts, health, running, mounts, nets, ports = row
            require(
                ident == cid
                and (owner, key) == (self.name, service)
                and running
                and health == "healthy",
                "database identity/health",
            )
            require(
                [
                    m.get("Name")
                    for m in mounts
                    if m["Destination"] == PGDATA and m["Type"] == "volume"
                ]
                == [db.volume],
                "wrong mount",
            )
            expected = {
                self.model["networks"][n]["name"]
                for n in self.model["services"][service]["networks"]
            }
            require(set(nets) == expected and not any((ports or {}).values()), "network isolation")
            require(
                run([*self.compose, "exec", "-T", service, "cat", "/proc/1/comm"], "postmaster")
                == "postgres",
                "temporary postmaster",
            )
            result[service] = (cid, started, restarts, db.volume, sorted(nets))
        require(
            set(run([*self.compose, "ps", "-a", "-q"], "only databases").splitlines())
            == {r[0] for r in result.values()},
            "unexpected service",
        )
        return result

    def cleanup(self):
        resources = self.resources()
        if not any(resources.values()):
            return
        require(resources["volume"] <= self.volumes, "unexpected volumes")
        for name, service, mounts in inspect(
            "container",
            resources["container"],
            [".Name", label(".Config.Labels", "com.docker.compose.service"), ".Mounts"],
        ):
            require(service in KEYS and name.lstrip("/") in self.plan.names, "unexpected container")
            require(
                {m["Name"] for m in mounts if m["Type"] == "volume"}
                == {f"{self.name}_{KEYS[service]}"},
                "unexpected mount",
            )
        run([*self.compose, "down", "-v"], "test cleanup", timeout=120)
        require(not any(self.resources().values()), f"{self.name}: leaked resources")


def check_rejected_target(target):
    remaining = target.resources()
    if not any(remaining.values()):
        return
    error = RuntimeError(f"{target.name}: rejected restore created resources {remaining}")
    # A negative overlay can point at the source. Never use compose down here.
    try:
        for name, driver, options, labels in inspect(
            "volume",
            remaining["volume"] & target.volumes,
            [".Name", ".Driver", ".Options", ".Labels"],
        ):
            labels = labels or {}
            key = labels.get("com.docker.compose.volume")
            if (
                key in KEYS.values()
                and name == f"{target.name}_{key}"
                and name in target.volumes
                and driver == "local"
                and not options
                and labels.get(PROJECT) == target.name
                and re.fullmatch("[0-9a-f]{32}", labels.get(OWNER, ""))
            ):
                run(["docker", "volume", "rm", name], "negative probe cleanup")
        leftovers = target.resources()
        if any(leftovers.values()):
            error.add_note(f"Left for inspection: {leftovers}")
    except (RuntimeError, ValueError, TypeError, KeyError, AttributeError) as cleanup:
        error.add_note(f"Cleanup failed: {cleanup}")
    raise error


@contextlib.contextmanager
def negative_probe(target, intact):
    require(not any(target.resources().values()), f"{target.name}: fixture already exists")
    with verify_after(intact), verify_after(lambda: check_rejected_target(target)):
        yield


def invoke(args, phase, expected=None):
    start = time.monotonic()
    p = subprocess.run(args, check=False, capture_output=True, text=True, timeout=360)
    if expected:
        require(p.returncode and expected in p.stderr, f"{phase}: expected {expected}")
    elif p.returncode:
        # Only the restore CLI has sanitized diagnostics.
        raise RuntimeError(phase + " failed " + (p.stderr[-350:] if "restore" in args else ""))
    print(f"{phase} {time.monotonic() - start:.2f}s", flush=True)


def verify_data(stack, state, nonce, late):
    for db, (user, dbname, tag) in ROLES.items():
        marker = f"{tag}_{nonce}"
        expected = "1|" + marker + ("\n2|late_" + marker if late else "")
        rows = stack.sql(db, "SELECT logid,message FROM vm_logs ORDER BY logid")
        require(rows == expected, f"{db}: marker mismatch")
        saved = state[db]
        main = db == "postgres"
        table = "ingest_receipts" if main else "log_receipts"
        require(stack.sql(db, f"SELECT sample_id FROM {table}") == marker, "receipt mismatch")
        sql = """SELECT current_user,current_database(),last_value,is_called FROM vm_logs_logid_seq;"""
        require(
            stack.sql(db, sql) == f"{user}|{dbname}|{2 if late else 1}|t",
            "role or sequence mismatch",
        )
        require(
            saved["sequence"] == 1
            and saved["is_called"]
            and saved["log_receipts"] == 1
            and saved["catalogue_revision"] == 17,
            "manifest mismatch",
        )
        if main:
            actual = stack.sql(
                db,
                "SELECT mode,hold_host_deletes,retention_enabled,installation_id,revision FROM logs_route CROSS JOIN logs_catalog_version",
            )
            require(
                actual == f"paused|t|f|{saved['installation']}|17" and saved["schema"] == 34,
                "source gate mismatch",
            )
        else:
            actual = stack.sql(
                db,
                "SELECT paused,installed_run,transfer_epoch,revision FROM logs_transfer_gate CROSS JOIN logs_sync",
            )
            require(
                actual == "t|fixture|4|17"
                and saved["installed_run"] == "fixture"
                and saved["transfer_epoch"] == 4
                and saved["schema"] == 3
                and saved["extended_receipts"] == 0,
                "logs gate mismatch",
            )


def rehearse(folder):
    nonce = secrets.token_hex(8)
    src = Stack(folder, "omnyorigin" + nonce, True)
    dst = Stack(folder, "omnycopy" + nonce)
    pair = folder / "pair"
    require(
        len(src.volumes | dst.volumes) == 4 and src.plan.networks.isdisjoint(dst.plan.networks),
        "shared resources",
    )
    require(src.model["networks"]["logs-storage"]["internal"], "logs network not internal")
    for stack in (src, dst):
        require(not any(stack.resources().values()), "test project already exists")
    with contextlib.ExitStack() as cleanup:
        cleanup.callback(src.cleanup)
        src.up()
        initial = src.snapshot()
        print("source", initial, flush=True)
        for db, (_, _, tag) in ROLES.items():
            src.sql(db, FIXTURES[db], tag + "_" + nonce)

        def rejected_backup(incomplete):
            def unchanged():
                require(src.snapshot() == initial, "source changed after refusal")
                verify_data(src, backup_failures.metadata(src), nonce, False)

            target = Stack(folder, "omnyincomplete" + secrets.token_hex(8))
            with negative_probe(target, unchanged):
                invoke(
                    target.pair("restore", incomplete),
                    "incomplete pair",
                    "incomplete or invalid pair",
                )

        backup_failures.exercise(src, initial, folder, invoke, rejected_backup)
        invoke(src.pair("backup", pair), "backup")
        manifest = json.loads((pair / "pair.json").read_text())
        state = manifest["state"]
        for db in KEYS:
            path = pair / (db + ".tar")
            with path.open("rb") as f:
                require(
                    hashlib.file_digest(f, "sha256").hexdigest() == manifest["archives"][db],
                    "backup checksum",
                )
            print(db, path.stat().st_size, "bytes")
        verify_data(src, state, nonce, False)
        for db, (_, _, tag) in ROLES.items():
            src.sql(db, "INSERT INTO vm_logs(message) VALUES (:'marker');", f"late_{tag}_{nonce}")

        def intact():
            require(src.snapshot() == initial, "source restarted or changed")
            verify_data(src, state, nonce, True)

        intact()
        negative_cases(folder, src, pair, intact)
        bad = folder / "bad-checksum"
        bad.mkdir()
        for file in ("pair.json", "postgres.tar"):
            os.link(pair / file, bad / file)
        (bad / "postgres-logs.tar").write_bytes(b"corrupt")
        invalid = Stack(folder, "omnybad" + secrets.token_hex(8))
        with negative_probe(invalid, intact):
            invoke(invalid.pair("restore", bad), "checksum", "checksum mismatch for postgres-logs")
        occupied_cases(folder, pair, intact)
        partial_restore(folder, pair, intact)
        concurrent_restore(folder, pair, intact)
        cleanup.callback(dst.cleanup)
        invoke(dst.pair("restore", pair), "restore")
        previous = set()
        for recreate in (False, True):
            start = time.monotonic()
            dst.up(recreate)
            current = dst.snapshot()
            ids = {r[0] for r in current.values()}
            require(
                len(ids | {r[0] for r in initial.values()}) == 4 and not ids & previous,
                "container reuse",
            )
            previous = ids
            verify_data(dst, state, nonce, False)
            intact()
            print(
                "recreate" if recreate else "start",
                round(time.monotonic() - start, 2),
                current,
                flush=True,
            )
        invoke(dst.pair("restore", pair), "occupied", "occupied")
        intact()
        require(dst.snapshot() == current, "changed occupied target")
        verify_data(dst, state, nonce, False)


def occupied_cases(folder, pair, intact):
    target = Stack(folder, "omnybusy" + secrets.token_hex(8))
    with negative_probe(target, intact):
        name = target.name + "-postgres-1"
        cid = run(
            [
                "docker",
                "create",
                "--name",
                name,
                "--tmpfs",
                PGDATA,
                "-p",
                "127.0.0.1::162/udp",
                "--entrypoint",
                "sleep",
                "postgres:16-alpine",
                "300",
            ],
            "port fixture",
        )
        with verify_after(lambda: run(["docker", "rm", "-fv", cid], "cleanup port fixture")):
            invoke(target.pair("restore", pair), "stopped automatic name", "occupied container")
            intact()
            run(["docker", "start", cid], "start port fixture")
            (ports,) = inspect("container", [cid], [".NetworkSettings.Ports"])
            port = ports[0]["162/udp"][0]["HostPort"]
            other = Stack(folder, "omnyudp" + secrets.token_hex(8))
            extra = folder / "udp.json"
            extra.write_text(
                json.dumps({"services": {"omny-gateway": {"ports": [f"{port}:163/udp"]}}})
            )
            with negative_probe(other, intact):
                invoke(other.pair("restore", pair, extra), "active dynamic UDP", "occupied port")


def partial_restore(folder, pair, intact):
    target = Stack(folder, "omnypartial" + secrets.token_hex(8))
    require(not any(target.resources().values()), "partial fixture already exists")
    broken = folder / "incomplete"
    broken.mkdir()
    os.link(pair / "postgres.tar", broken / "postgres.tar")
    data = b"invalid test tar"
    (broken / "postgres-logs.tar").write_bytes(data)
    manifest = json.loads((pair / "pair.json").read_text())
    manifest["archives"]["postgres-logs"] = hashlib.sha256(data).hexdigest()
    (broken / "pair.json").write_text(json.dumps(manifest))
    try:
        invoke(target.pair("restore", broken), "second extraction", "extract postgres-logs")
        intact()
        require(target.resources()["volume"] == target.volumes, "missing partial target")
        db = target.plan.databases[0]
        run(
            [
                "docker",
                "run",
                "--rm",
                "--network",
                "none",
                "--mount",
                f"type=volume,source={db.volume},target={PGDATA},readonly,volume-nocopy",
                "--entrypoint",
                "test",
                db.image,
                "-s",
                PGDATA + "/PG_VERSION",
            ],
            "first archive retained",
        )
        invoke(target.pair("restore", pair), "partial retry", "occupied")
        intact()
    finally:
        target.cleanup()


def concurrent_restore(folder, pair, intact):
    # Pause a real writer immediately after acquiring the daemon reservation.
    target = Stack(folder, "omnyrace" + secrets.token_hex(8))
    require(not any(target.resources().values()), "race fixture already exists")
    code = """
import json,sys
from pathlib import Path
sys.path.insert(0,sys.argv[1])
from backup import logs_pair,restore_pair
admit=restore_pair.admit
def barrier(*args):
    result=admit(*args)
    restore_pair.admit=admit
    print("reserved",flush=True)
    if sys.stdin.readline()!="continue\\n":
        raise RuntimeError("cancelled")
    return result
restore_pair.admit=barrier
logs_pair.restore(json.loads(sys.argv[2]),Path(sys.argv[3]))
"""
    args = [sys.executable, "-c", code, str(DEPLOY), json.dumps(target.compose), str(pair)]
    try:
        with subprocess.Popen(
            args, cwd=folder, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True
        ) as writer:
            try:
                require(
                    select.select([writer.stdout], [], [], 60)[0]
                    and writer.stdout.readline() == "reserved\n",
                    "writer barrier",
                )
                invoke(
                    target.pair("restore", pair), "concurrent writer", "reserve omny-restore-lock-"
                )
                require(not any(target.resources().values()), "second writer created resources")
                intact()
                writer.communicate("continue\n", timeout=240)
                require(
                    writer.returncode == 0 and target.resources()["volume"] == target.volumes,
                    "first writer failed",
                )
            finally:
                if writer.poll() is None:
                    writer.terminate()
                    try:
                        writer.wait(timeout=30)
                    except subprocess.TimeoutExpired:
                        writer.kill()
    finally:
        target.cleanup()


def negative_cases(folder, src, pair, intact):
    for reason, override in (
        ("fixed container_name", {"services": {"postgres": {"container_name": "omny-postgres"}}}),
        ("unsafe volumes", {"volumes": {"logs_pgdata": {"name": src.plan.databases[0].volume}}}),
        ("8080/tcp", {"services": {"omny-frontend": {"ports": ["127.0.0.1:8080:80"]}}}),
        ("10162/udp", {"services": {"omny-gateway": {"ports": ["10162:162/udp"]}}}),
    ):
        target = Stack(folder, "omnyreject" + secrets.token_hex(8))
        extra = folder / "negative.json"
        extra.write_text(json.dumps(override))
        with negative_probe(target, intact):
            invoke(target.pair("restore", pair, extra), reason, reason)


def main():
    allowed = (
        "HOME",
        "PATH",
        "DOCKER_CONFIG",
        "DOCKER_CONTEXT",
        "DOCKER_HOST",
        "TMPDIR",
        "PYTHONPYCACHEPREFIX",
    )
    with tempfile.TemporaryDirectory() as temp:
        folder = Path(temp).resolve()
        original = os.environ.copy()
        try:
            os.environ.clear()
            os.environ.update({k: original[k] for k in allowed if k in original})
            prepare(folder)
            check_delivery(folder)
            rehearse(folder)
        finally:
            os.environ.clear()
            os.environ.update(original)
    print("Both PostgreSQL copies verified, source unchanged, cleanup complete")


if __name__ == "__main__":
    main()
