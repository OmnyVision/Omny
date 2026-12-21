"""Lifecycle, process execution and API access for isolated Compose projects."""

import json
import os
import subprocess
import tempfile
import time
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path
from urllib.error import HTTPError
from urllib.request import Request, urlopen

DEPLOY = Path(__file__).resolve().parents[2]
ROOT = Path(os.environ.get("OMNY_BUILD_ROOT", DEPLOY.parent))


def run(*args, timeout=120, **kwargs):
    return subprocess.run(args, check=True, timeout=timeout, **kwargs)


def output(*args):
    return run(*args, stdout=subprocess.PIPE, text=True).stdout.strip()


@contextmanager
def verify_after(check):
    """Report secondary failures without replacing the original probe failure."""
    primary = None
    try:
        yield
    except BaseException as error:
        primary = error
        raise
    finally:
        try:
            check()
        except Exception as error:
            if primary is None:
                raise
            primary.add_note(str(error))
            for note in getattr(error, "__notes__", ()):
                primary.add_note(note)


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def until(check, timeout=90, *, description=None, interval=1):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = check()
        if value:
            return value
        time.sleep(interval)
    raise TimeoutError(description or check.__name__)


def request(origin, path, token="", *, timeout=10):
    headers = {"Authorization": "Bearer " + token} if token else {}
    try:
        with urlopen(Request(origin + path, headers=headers), timeout=timeout) as r:
            return r.status, json.load(r)
    except HTTPError as e:
        return e.code, json.load(e)


@contextmanager
def workspace():
    """Scope generated credentials and paths to a single scenario."""
    previous = os.environ.copy()
    try:
        with tempfile.TemporaryDirectory() as directory:
            yield Path(directory)
    finally:
        for key in os.environ.keys() - previous.keys():
            del os.environ[key]
        os.environ.update(previous)


@dataclass(frozen=True)
class Database:
    service: str
    user: str
    name: str
    password_key: str

    def psql(self, *, quiet=False) -> list[str]:
        return [
            "exec",
            "-T",
            self.service,
            "psql",
            "-XqAt" if quiet else "-XAt",
            "-v",
            "ON_ERROR_STOP=1",
            "-U",
            self.user,
            "-d",
            self.name,
        ]


SERVER_DB = Database("postgres", "omny", "omny", "POSTGRES_PASSWORD")
LOGS_DB = Database("postgres-logs", "postgres", "omny_logs", "LOGS_ADMIN_PASSWORD")


class Project:
    """One Compose project, including its endpoint mapping and authenticated API."""

    def __init__(self, name: str, directory: Path, config: dict):
        self.name = name
        self.file = directory / (name + ".json")
        self.configure(config)
        self.command = ["docker", "compose", "-p", name, "-f", str(self.file)]
        self.token = ""

    def configure(self, config: dict) -> None:
        self.file.write_text(json.dumps(config))

    def __enter__(self):
        return self

    def __exit__(self, exc_type, error, traceback):
        try:
            self.compose("down", "-v", "--remove-orphans")
        except (OSError, subprocess.SubprocessError) as cleanup:
            if error is None:
                raise
            error.add_note(f"Cleanup of {self.name} failed: {cleanup}")

    def compose(self, *args, **kwargs):
        return run(*self.command, *args, **kwargs)

    def published_port(self, service: str, internal: int) -> int:
        # Docker can change an ephemeral port on restart.
        published = output(*self.command, "port", service, str(internal))
        return int(published.rsplit(":", 1)[1])

    def address(self, service: str, internal: int) -> str:
        return f"127.0.0.1:{self.published_port(service, internal)}"

    def url(self, service: str, internal: int) -> str:
        return "http://" + self.address(service, internal)

    def bootstrap(self, password: str) -> None:
        self.connect()
        login = {"username": "verify", "password": password}
        self.request("/users", dict(login, role="admin"))
        self.token = self.request("/auth/login", login)["token"]

    def up(self, *services, profile=None):
        options = ["--profile", profile] if profile else []
        self.compose(
            *options,
            "up",
            "-d",
            "--no-build",
            "--wait",
            "--wait-timeout",
            "150",
            *services,
            timeout=190,
        )

    def port(self, target):
        return self.published_port("omny-server", target)

    def connect(self):
        self.api = f"http://127.0.0.1:{self.port(8080)}/api/v1"

    def request(self, path, body=None):
        headers = {"Content-Type": "application/json"}
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        data = json.dumps(body).encode() if body is not None else None
        with urlopen(Request(self.api + path, data=data, headers=headers), timeout=5) as reply:
            return json.load(reply)["result"]

    def sql(self, query: str) -> str:
        return output(*self.command, *SERVER_DB.psql(), "-c", query)

    def logs_sql(self, query: str) -> str:
        return output(*self.command, *LOGS_DB.psql(), "-c", query)

    def dsn(self, *, logs: bool) -> str:
        db = LOGS_DB if logs else SERVER_DB
        address = self.address(db.service, 5432)
        return f"postgres://{db.user}:{os.environ[db.password_key]}@{address}/{db.name}?sslmode=disable"

    @contextmanager
    def block_writes(self, table: str, *, logs: bool):
        """Keep a dedicated psql session alive until the scenario releases the lock."""
        if table not in ("vm_logs", "sample_owners", "logs_access_authority"):
            raise ValueError(f"Unknown fixture table {table}")
        db = LOGS_DB if logs else SERVER_DB
        cmd = [*self.command, *db.psql(quiet=True)]
        with subprocess.Popen(
            cmd, text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE
        ) as session:
            try:
                session.stdin.write(f"BEGIN; LOCK TABLE {table} IN SHARE MODE;\n\\echo locked\n")
                session.stdin.flush()
                require(session.stdout.readline().strip() == "locked", f"failed to lock {table}")
                yield
            finally:
                session.stdin.close()
                require(session.wait(timeout=10) == 0, f"failed to release {table}")

    def history(self, item):
        return (
            self.request(f"/history?itemids={item}&time_from=0&time_till={int(time.time()) + 1}")
            or []
        )

    def host_item(self, host, key, kind):
        host_id = self.request("/hosts", {"name": host, "visible_name": host})["hostid"]
        item = self.request(
            "/items",
            {
                "hostid": host_id,
                "name": key,
                "key": key,
                "type": kind,
                "value_type": 3,
                "delay": "5",
            },
        )
        return host_id, item["itemid"]


def export_revision(destination: Path, revision: str, *modules: str) -> None:
    """Materialize historical sources without switching the working tree."""
    destination.mkdir(exist_ok=True)
    with subprocess.Popen(
        ["git", "archive", revision, *modules], cwd=ROOT, stdout=subprocess.PIPE
    ) as archive:
        run("tar", "-xf", "-", "-C", destination, stdin=archive.stdout)
        require(archive.wait() == 0, f"git archive failed for {revision}")


LOG_STAND = json.loads((DEPLOY / "verify/logs-stand.json").read_text())
RELEASE_020 = LOG_STAND["release"]["revision"]
