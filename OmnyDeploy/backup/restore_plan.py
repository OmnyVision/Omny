"""Read-only admission of a new Compose project for physical restore."""

import hashlib
import ipaddress
import json
import re
import subprocess
from dataclasses import dataclass

PGDATA = "/var/lib/postgresql/data"
PROTOCOLS = ("tcp", "udp", "sctp")
KEYS = {"postgres": "postgres_data", "postgres-logs": "logs_pgdata"}
PROJECT = "com.docker.compose.project"
OWNER = "omny.restore.id"


def run(argv, phase, *, stdin=subprocess.DEVNULL, timeout=60):
    try:
        return subprocess.run(
            argv, stdin=stdin, capture_output=True, text=True, check=True, timeout=timeout
        ).stdout.strip()
    except (OSError, UnicodeError, subprocess.SubprocessError) as exc:
        raise RuntimeError(f"{phase}: Docker command failed ({type(exc).__name__})") from None


@dataclass(frozen=True)
class Database:
    service: str
    volume: str
    image: str


@dataclass(frozen=True)
class Port:
    host: str
    first: int
    last: int
    protocol: str

    def overlaps(self, other):
        wildcard = {"0.0.0.0", "::", ""}
        return (
            self.protocol == other.protocol
            and self.first <= other.last
            and other.first <= self.last
            and (self.host == other.host or self.host in wildcard or other.host in wildcard)
        )

    def __str__(self):
        end = f"-{self.last}" if self.first != self.last else ""
        return f"{self.host or '*'}:{self.first}{end}/{self.protocol}"


def binding(host, published, protocol):
    host = str(ipaddress.ip_address(host)) if host else ""
    if protocol not in PROTOCOLS:
        raise ValueError
    start, _, end = str(published).partition("-")
    first, last = int(start), int(end or start)
    if not 1 <= first <= last <= 65535 or str(published) not in (str(first), f"{first}-{last}"):
        raise ValueError
    return Port(host, first, last, protocol)


@dataclass(frozen=True)
class Plan:
    project: str
    databases: tuple[Database, ...]
    volumes: frozenset[str]
    networks: frozenset[str]
    names: frozenset[str]
    ports: tuple[tuple[str, Port], ...]
    fingerprint: str


def resources(model, kind, driver):
    result = set()
    for key, resource in model[kind].items():
        name = resource["name"]
        if (
            name != f"{model['name']}_{key}"
            or resource.get("external")
            or resource.get("driver", driver) != driver
            or resource.get("driver_opts")
            or resource.get("ipam")
            or resource.get("labels", {}).get(OWNER)
        ):
            raise RuntimeError(f"unsafe {kind} {key}: {name}")
        result.add(name)
    return frozenset(result)


def check_mount(service, spec):
    if (
        spec.get("environment", {}).get("PGDATA", PGDATA) != PGDATA
        or spec.get("volumes_from")
        or spec.get("privileged")
    ):
        raise RuntimeError(f"{service}: unsupported PGDATA")
    if spec.get("tmpfs") or spec.get("configs") or spec.get("secrets"):
        raise RuntimeError(f"{service}: unsupported mounts")
    mounts = spec.get("volumes", [])
    matches = [m for m in mounts if m["target"] == PGDATA]
    if len(matches) != 1:
        raise RuntimeError(f"{service}: missing or ambiguous PGDATA mount")
    main = matches[0]
    if (
        main["type"] != "volume"
        or main.get("source") != KEYS[service]
        or main.get("read_only")
        or main.get("volume", {}).get("subpath")
    ):
        raise RuntimeError(f"{service}: expected volume {KEYS[service]} at PGDATA")
    for mount in mounts:
        if mount is main:
            continue
        if not (
            mount["target"] == "/docker-entrypoint-initdb.d"
            and mount["type"] == "bind"
            and mount.get("read_only")
        ):
            raise RuntimeError(f"{service}: unsupported additional mount at {mount['target']}")


def plan(model):
    project = model["name"]
    if not re.fullmatch("[a-z0-9][a-z0-9_-]*", project):
        raise ValueError
    volumes = resources(model, "volumes", "local")
    networks = resources(model, "networks", "bridge")
    services = model["services"]
    databases = []
    for service, key in KEYS.items():
        if service not in services or key not in model["volumes"]:
            raise RuntimeError(f"{service}: required service or volume missing")
        spec = services[service]
        check_mount(service, spec)
        if not spec.get("image") or spec["image"].startswith("-"):
            raise RuntimeError(f"{service}: database image required")
        databases.append(Database(service, model["volumes"][key]["name"], spec["image"]))
    names = set()
    ports = []
    for service, spec in services.items():
        if (
            spec.get("network_mode")
            or not spec.get("networks")
            or not set(spec["networks"]).issubset(model["networks"])
            or spec.get("deploy", {}).get("replicas", 1) != 1
            or spec.get("scale", 1) != 1
        ):
            raise RuntimeError(f"{service}: unsupported network or scale")
        for mount in spec.get("volumes", []):
            if mount.get("source") in KEYS.values() and mount.get("source") != KEYS.get(service):
                raise RuntimeError(f"{service}: shared PGDATA volume")
        if spec.get("container_name"):
            raise RuntimeError(f"{service}: fixed container_name {spec['container_name']}")
        names.update((f"{project}-{service}-1", f"{project}_{service}_1"))
        for entry in spec.get("ports", []):
            host = entry.get("host_ip", "")
            published = entry.get("published", "")
            if str(published) in ("", "0"):
                if not host or not ipaddress.ip_address(host).is_loopback:
                    raise RuntimeError(f"{service}: require loopback for dynamic port")
                continue
            port = binding(host, published, entry.get("protocol", "tcp"))
            for other, used in ports:
                if port.overlaps(used):
                    raise RuntimeError(f"{service}: port {port} overlaps {other} {used}")
            ports.append((service, port))
    fingerprint = hashlib.sha256(json.dumps(model, sort_keys=True).encode()).hexdigest()
    return Plan(
        project, tuple(databases), volumes, networks, frozenset(names), tuple(ports), fingerprint
    )


def render(compose):
    if list(compose[:2]) != ["docker", "compose"] or compose.count("-p") != 1:
        raise RuntimeError("expected docker compose with one explicit -p project")
    raw = run([*compose, "config", "--format", "json"], "target config")
    try:
        project = compose[compose.index("-p") + 1]
        result = plan(json.loads(raw))
        if result.project != project:
            raise RuntimeError("target project mismatch")
        return result
    except RuntimeError as error:
        raise RuntimeError(f"restore target {project}: {error}") from None
    except (KeyError, IndexError, ValueError, TypeError, AttributeError):
        raise RuntimeError("invalid target Compose model or project") from None


def inspect(kind, ids, fields):
    ids = list(ids)
    fmt = "[" + ",".join("{{json " + field + "}}" for field in fields) + "]"
    for start in range(0, len(ids), 64):
        group = ids[start : start + 64]
        lines = run(
            ["docker", kind, "inspect", "--format", fmt, *group], f"target {kind} inspect"
        ).splitlines()
        if len(lines) != len(group):
            raise RuntimeError(f"incomplete {kind} inventory")
        for line in lines:
            yield json.loads(line)


def label(field, key):
    return f'(index {field} "{key}")'


def inventory(compose, target, owned=None):
    project = target.project
    if run([*compose, "ps", "-a", "-q"], f"{project} ps"):
        raise RuntimeError(f"{project}: occupied target project")
    ids = run(["docker", "ps", "-aq", "--no-trunc"], "target containers").splitlines()
    fields = [
        ".Name",
        label(".Config.Labels", PROJECT),
        ".NetworkSettings.Ports",
        ".Mounts",
        ".NetworkSettings.Networks",
    ]
    for name, owner, ports, mounts, nets in inspect("container", ids, fields):
        name = name.lstrip("/")
        if owner == project or name in target.names:
            raise RuntimeError(f"{project}: occupied container {name}")
        for mount in mounts or []:
            if mount.get("Name") in target.volumes:
                raise RuntimeError(f"{project}: attached volume {mount['Name']}")
        if target.networks.intersection(nets or {}):
            raise RuntimeError(f"{project}: attached network")
        if not target.ports:
            continue
        for key, bindings in (ports or {}).items():
            container_port, protocol = key.split("/")
            if (
                protocol not in PROTOCOLS
                or not container_port.isdecimal()
                or not 1 <= int(container_port) <= 65535
            ):
                raise ValueError("invalid container port")
            for item in bindings or []:
                # Routed Docker networks expose the container port without a host port.
                if item["HostPort"] == "" and item["HostIp"] in ("::", "0.0.0.0"):
                    continue
                actual = binding(item["HostIp"], item["HostPort"], protocol)
                for service, port in target.ports:
                    if port.overlaps(actual):
                        raise RuntimeError(f"{project}/{service}: occupied port {port} by {actual}")
    if target.ports:
        service, port = target.ports[0]
        raise RuntimeError(f"{project}/{service}: fixed port {port}, apply restore overlay last")
    for kind, expected in (("network", target.networks), ("volume", target.volumes)):
        listing = ["docker", kind, "ls", "--format", "{{.Name}}"]
        names = set(run(listing, f"{kind} list").splitlines())
        labelled = set(
            run([*listing, "--filter", f"label={PROJECT}={project}"], f"{kind} owners").splitlines()
        )
        relevant = (names & expected) | labelled
        if kind == "network":
            for name, owner, connections in inspect(
                kind, relevant, [".Name", label(".Labels", PROJECT), ".Containers"]
            ):
                raise RuntimeError(f"{project}: occupied network {name}")
            continue
        allowed = {db.volume for db in target.databases} if owned else set()
        fields = [
            ".Name",
            ".Driver",
            ".Options",
            label(".Labels", PROJECT),
            label(".Labels", OWNER),
            label(".Labels", "com.docker.compose.volume"),
            ".CreatedAt",
        ]
        found = {}
        for name, driver, opts, owner, token, key, created in inspect(kind, relevant, fields):
            if (
                not created
                or name != f"{project}_{key}"
                or name not in allowed
                or owner != project
                or token != owned
                or driver != "local"
                or opts
            ):
                raise RuntimeError(f"{project}: occupied or unsafe volume {name}")
            found[name] = created
        if set(found) != allowed:
            raise RuntimeError(f"{project}: missing target volume")
        # Image defaults matter when Compose omits PGDATA. Never dump Config.Env.
        metadata = (
            "{{.Id}} {{range .Config.Env}}"
            '{{if or (eq (index (split . "=") 0) "PGDATA") (eq (index (split . "=") 0) "PG_MAJOR")}}'
            "{{.}} {{end}}{{end}}"
        )
        for db in target.databases:
            details = run(
                ["docker", "image", "inspect", "--format", metadata, db.image],
                f"{project}/{db.service}: inspect local image",
            ).split()
            if not details or sorted(details[1:]) != [f"PGDATA={PGDATA}", "PG_MAJOR=16"]:
                raise RuntimeError(f"{project}/{db.service}: unsupported image PGDATA or major")
            found[db.volume] = (found.get(db.volume), details[0])
        return found
