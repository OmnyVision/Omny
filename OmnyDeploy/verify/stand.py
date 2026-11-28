import argparse
import copy
import hashlib
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time
from urllib.request import Request, urlopen


DEPLOY = Path(__file__).resolve().parents[1]
ROOT = Path(os.environ.get("OMNY_BUILD_ROOT", DEPLOY.parent))
RESULTS = DEPLOY / "verify-results"


def run(*args, timeout=120, **kwargs):
    return subprocess.run(args, check=True, timeout=timeout, **kwargs)


def output(*args):
    return run(*args, stdout=subprocess.PIPE, text=True).stdout.strip()


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def until(check, timeout=90):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = check()
        if value:
            return value
        time.sleep(1)
    raise TimeoutError(check.__name__)


class Project:
    def __init__(self, name, directory, config):
        self.name = name
        self.file = directory / (name + ".json")
        self.file.write_text(json.dumps(config))
        self.command = ["docker", "compose", "-p", name, "-f", str(self.file)]
        self.token = ""

    def up(self, *services, profile=None):
        options = ["--profile", profile] if profile else []
        run(*self.command, *options, "up", "-d", "--no-build", "--wait", "--wait-timeout", "150", *services, timeout=190)

    def port(self, target):
        address = output(*self.command, "port", "omny-server", str(target))
        return int(address.rsplit(":", 1)[1])

    def connect(self):
        self.api = f"http://127.0.0.1:{self.port(8080)}/api/v1"

    def request(self, path, body=None):
        headers = {"Content-Type": "application/json"}
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        data = json.dumps(body).encode() if body is not None else None
        with urlopen(Request(self.api + path, data=data, headers=headers), timeout=5) as reply:
            return json.load(reply)["result"]

    def sql(self, query):
        return output(*self.command, "exec", "-T", "postgres", "psql", "-XAt",
                      "-v", "ON_ERROR_STOP=1", "-U", "omny", "-d", "omny", "-c", query)

    def history(self, item):
        return self.request(f"/history?itemids={item}&time_from=0&time_till={int(time.time())+1}") or []

    def host_item(self, host, key, kind):
        host_id = self.request("/hosts", {"name": host, "visible_name": host})["hostid"]
        item = self.request("/items", {"hostid": host_id, "name": key, "key": key,
                                      "type": kind, "value_type": 3, "delay": "5"})
        return host_id, item["itemid"]


def compose_model():
    def load(file):
        return json.loads(output("docker", "compose", "-f", str(DEPLOY / file),
                                 "config", "--format", "json"))
    model = load("docker-compose.yml")
    production = load("docker-compose.prod.yml")
    model.pop("name", None)
    for resource in [*model["volumes"].values(), *model["networks"].values()]:
        resource.pop("name", None)
    build_names = set(model["services"])
    prod_names = set(production["services"])
    require(build_names == prod_names,
            f"Service mismatch: build only {sorted(build_names-prod_names)}, production only {sorted(prod_names-build_names)}")
    for name, service in model["services"].items():
        if "build" in service:
            context = Path(service["build"]["context"]).relative_to(DEPLOY.parent)
            service["build"]["context"] = str(ROOT / context)
        require(service["image"] == production["services"][name]["image"], f"Image mismatch for {name}")
        service.pop("container_name", None)
        service.pop("ports", None)
    model["services"]["omny-server"]["ports"] = ["127.0.0.1::8080", "127.0.0.1::10051"]
    return model


def bootstrap(project, password):
    project.connect()
    login = {"username": "verify", "password": password}
    project.request("/users", dict(login, role="admin"))
    project.token = project.request("/auth/login", login)["token"]


def smoke(project, password):
    bootstrap(project, password)
    host = "verify-active"
    key = "verify.sequence"
    host_id, item = project.host_item(host, key, 7)
    clock = int(time.time())
    port = project.port(10051)
    for kind, fields in [("agent data", {"key": key, "value": "1729"}),
                         ("log data", {"source": "verify", "message": "sequence-1729"})]:
        row = dict(fields, host=host, clock=clock, ns=1729)
        with socket.create_connection(("127.0.0.1", port), timeout=5) as conn:
            conn.sendall(json.dumps({"request": kind, "host": host, "data": [row]}).encode() + b"\n")
            response = json.loads(conn.makefile("rb").readline(8192))
            require(response.get("response") == "success" and "failed: 0;" in response["info"], kind)
    control = (host_id, item, clock)
    verify_control(project, control)
    return control


def verify_control(project, control):
    host, item, clock = control
    require(project.request(f"/hosts/{host}")["name"] == "verify-active", "Host mismatch")
    require(project.request(f"/items/{item}")["key"] == "verify.sequence", "Item mismatch")
    points = until(lambda: project.history(item))
    require([(p["clock"], p["ns"], p["value"]) for p in points] == [(clock, 1729, "1729")], "Metric mismatch")
    logs = until(lambda: project.request(f"/logs?hostid={host}&source=verify"))
    require([(p["clock"], p["ns"], p["message"]) for p in logs] ==
            [(clock, 1729, "sequence-1729")], "Log mismatch")


def migration_state(project):
    return project.sql("select version, applied_at from schema_migrations order by version")


def restore(source, target, control, password, directory, report):
    before = migration_state(source)
    report["database"] = source.sql("select version(), extversion from pg_extension where extname='timescaledb'")
    backup = directory / "base.tar"
    with backup.open("wb") as archive:
        run(*source.command, "exec", "-T", "postgres", "pg_basebackup", "-U", "omny",
            "-Ft", "-D", "-", "-X", "fetch", "--checkpoint=fast", stdout=archive, timeout=300)
    report["backup_finished_at"] = time.time()
    with backup.open("rb") as archive:
        report["backup_sha256"] = hashlib.file_digest(archive, "sha256").hexdigest()
    later_host = source.request("/hosts", {"name": "after-backup", "visible_name": "after-backup"})
    report["post_backup_hostid"] = later_host["hostid"]
    fault_time = time.time()
    run(*source.command, "stop", "omny-server", "postgres")
    started = time.monotonic()
    with backup.open("rb") as archive:
        run(*target.command, "run", "--rm", "--no-deps", "-T", "--entrypoint", "sh", "postgres",
            "-ec", 'test -z "$(ls -A "$PGDATA")"; tar -xf - -C "$PGDATA"; chown -R postgres:postgres "$PGDATA"; chmod 700 "$PGDATA"',
            stdin=archive, timeout=300)
    target.up("omny-server")
    report["restored_ready_at"] = time.time()
    target.connect()
    target.token = target.request("/auth/login", {"username": "verify", "password": password})["token"]
    verify_control(target, control)
    report["rto_seconds"] = time.monotonic() - started
    require(target.sql("select count(*) from hosts where name='after-backup'") == "0", "Backup boundary mismatch")
    require(migration_state(target) == before, "Migration ledger mismatch")
    last = max(row["clock"] for row in target.history(control[1]))
    report.update(last_restored_clock=last, failure_at=fault_time, rpo_seconds=fault_time-last,
                  restore="passed")


def shard_model(model, directory):
    config = copy.deepcopy(model)
    services = config["services"]
    server = services["omny-server"]
    source = (DEPLOY / "config/omny-server.yaml").read_text()
    for name, role, index in [("worker-0", "worker", 0), ("worker-1", "worker", 1), ("omny-server", "api", 0)]:
        path = directory / (name + ".yaml")
        path.write_text(source + f"\nrole: {role}\nworker_id: {index}\nworker_count: 2\n")
        service = copy.deepcopy(server)
        service["volumes"][0]["source"] = str(path)
        if role == "worker":
            service.pop("ports")
            service.pop("healthcheck")
            service["profiles"] = ["failover"]
        services[name] = service
    return config


def worker_owner(host_id, active_ids):
    hash_value = 0xcbf29ce484222325
    for byte in str(host_id).encode("ascii"):
        hash_value ^= byte
        hash_value = (hash_value * 0x100000001b3) & 0xffffffffffffffff
    return sorted(active_ids)[hash_value % len(active_ids)]


def failover(project, password, report):
    project.up("omny-server")
    bootstrap(project, password)
    key = "omny[values,processed]"
    workers = ["worker-0", "worker-1"]
    shards = {}
    for i in range(20):
        host, item = project.host_item(f"verify-shard-{i}", key, 5)
        shards[worker_owner(host, workers)] = item
        if len(shards) == 2:
            break
    require(len(shards) == 2, "Missing second shard")
    project.up(*workers, profile="failover")
    leases = "select worker_id from worker_leases where expires_at > extract(epoch from now()) order by worker_id"
    until(lambda: project.sql(leases).splitlines() == workers)
    warm = int(time.time())
    until(lambda: all(sum(row["clock"] > warm for row in project.history(item)) >= 2 for item in shards.values()))
    run(*project.command, "stop", "worker-0")
    stopped = time.time()
    with urlopen(project.api.removesuffix("/api/v1") + "/readyz", timeout=5) as response:
        require(response.status == 200, "API readiness")
    report["api_ready_observed_after_stop_seconds"] = time.time() - stopped
    until(lambda: project.sql(leases).splitlines() == ["worker-1"])
    expired = time.time()
    for owner, item in shards.items():
        def recovered_samples():
            rows = project.history(item)
            return rows if sum(row["clock"] > expired for row in rows) >= 2 else []

        values = until(recovered_samples)
        clocks = sorted(row["clock"] + row["ns"] / 1e9 for row in values if row["clock"] >= warm)
        old = max(t for t in clocks if t <= stopped)
        new = min(t for t in clocks if t > stopped)
        slots = [round((t-old)/5) for t in clocks if t >= old]
        report[f"shard_{owner}"] = dict(item=item, clocks=clocks, gap_seconds=new-old,
                                      missing_poll_slots=max(slots)+1-len(set(slots)),
                                      extra_polls=len(slots)-len(set(slots)))
    report["failover"] = "passed"


def verify(profile, directory, report):
    model = compose_model()
    project_id = "omnyverify" + secrets.token_hex(6)
    main = Project(project_id, directory, model)
    projects = [main]
    password = secrets.token_hex(20)
    try:
        revisions = {}
        report["step"] = "build"
        for line in (DEPLOY / "verify/revisions.tsv").read_text().splitlines():
            directory_name, _, _ = line.split()
            module = ROOT / directory_name
            revisions[directory_name] = output("git", "-C", module, "rev-parse", "HEAD")
            if (module / "go.mod").exists():
                run("go", "build", "./...", cwd=module, timeout=600)
        revisions["omny-deploy"] = output("git", "-C", DEPLOY, "rev-parse", "HEAD")
        report.update(revisions=revisions, project=project_id,
                      deploy_worktree=output("git", "-C", DEPLOY, "status", "--porcelain"))
        frontend = ROOT / "OmnyFrontend"
        run("npm", "ci", cwd=frontend, timeout=300)
        run("npm", "run", "build", cwd=frontend, timeout=300)
        run(*main.command, "build", "--no-cache", timeout=1200)
        run("docker", "build", "--no-cache", "-f", ROOT / "OmnyMigrate/Dockerfile",
            "-t", "omny-migrate:0.1.0", ROOT, timeout=600)
        report["step"] = "startup"
        main.up()
        report["images"] = output(*main.command, "images")
        report["step"] = "smoke"
        control = smoke(main, password)
        report.update(smoke="passed", control=control)
        if profile == "recovery":
            restored = Project(project_id+"restore", directory, model)
            shards = Project(project_id+"shards", directory, shard_model(model, directory))
            projects.extend([restored, shards])
            report["step"] = "restore"
            restore(main, restored, control, password, directory, report)
            report["step"] = "failover"
            failover(shards, password, report)
    finally:
        cleanup_errors = []
        for project in reversed(projects):
            try:
                report[project.name + "_containers"] = output(*project.command, "--profile", "*", "ps", "-a")
                ids = output(*project.command, "--profile", "*", "ps", "-aq").splitlines()
                health = {}
                for container in ids:
                    state = output("docker", "inspect", "-f", "{{json .State.Health}}", container)
                    health[container] = json.loads(state) if state != "<no value>" else None
                health_text = json.dumps(health)
                logs = output(*project.command, "--profile", "*", "logs", "--no-color", "--tail", "200")
                for secret in [password, os.environ["JWT_SECRET"], os.environ["POSTGRES_PASSWORD"], project.token]:
                    if secret:
                        health_text = health_text.replace(secret, "[redacted]")
                        logs = logs.replace(secret, "[redacted]")
                report[project.name + "_health"] = json.loads(health_text)
                (RESULTS / (project.name + ".log")).write_text(logs)
            except (OSError, subprocess.SubprocessError, ValueError) as error:
                report[project.name + "_diagnostics_error"] = type(error).__name__
            try:
                run(*project.command, "--profile", "*", "down", "-v", "--remove-orphans")
            except (OSError, subprocess.SubprocessError) as error:
                cleanup_errors.append(project.name)
        report["cleanup_errors"] = cleanup_errors
        if cleanup_errors and not sys.exc_info()[0]:
            raise RuntimeError("Compose cleanup failed")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("profile", choices=["smoke", "recovery"])
    args = parser.parse_args()
    os.environ.update(POSTGRES_PASSWORD=secrets.token_hex(24), JWT_SECRET=secrets.token_hex(32),
                      POSTGRES_DB="omny", POSTGRES_USER="omny")
    RESULTS.mkdir(exist_ok=True)
    report = dict(profile=args.profile, status="failed")
    try:
        with tempfile.TemporaryDirectory() as temporary:
            verify(args.profile, Path(temporary), report)
        report["status"] = "passed"
    finally:
        (RESULTS / "report.json").write_text(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
