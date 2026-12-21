"""Coordinated physical Compose backup; restores only into two empty PGDATA volumes."""

import argparse
import contextlib
import hashlib
import json
import math
import os
import re
import signal
import tempfile
import time
import uuid
from pathlib import Path

if __package__:
    from .backup_session import BackupSession
    from .restore_pair import restore_archives
else:
    from backup_session import BackupSession
    from restore_pair import restore_archives

DATABASES = ("postgres", "postgres-logs")


def state_queries(legacy):
    states = {
        "postgres": """SELECT json_build_object('catalogue_revision',(SELECT revision FROM logs_catalog_version),
            'installation',(SELECT installation_id FROM logs_route),'schema',(SELECT max(version) FROM schema_migrations),'sequence',last_value,'is_called',is_called,
            'log_receipts',(SELECT count(*) FROM ingest_receipts WHERE value_type=-1)) FROM vm_logs_logid_seq""",
        "postgres-logs": """SELECT json_build_object('catalogue_revision',(SELECT revision FROM logs_sync),
            'installed_run',(SELECT installed_run FROM logs_transfer_gate),
            'transfer_epoch',(SELECT to_jsonb(g)->'transfer_epoch' FROM logs_transfer_gate g),
            'extended_receipts',(SELECT count(*) FROM log_receipts WHERE octet_length(sample_id)>128),
            'schema',(SELECT max(version) FROM logs_schema_version),'sequence',last_value,'is_called',is_called,
            'log_receipts',(SELECT count(*) FROM log_receipts)) FROM vm_logs_logid_seq""",
    }
    if not legacy:
        states[
            "postgres"
        ] = """SELECT json_build_object('catalogue_revision',(SELECT revision FROM logs_catalog_version),
            'installation',installation_id,'ownership_generation',to_jsonb(logs_route)->'ownership_generation',
            'schema',(SELECT max(version) FROM schema_migrations),
            'legacy_logs_retired',true) FROM logs_route WHERE singleton"""
    return states


def number(value):
    return type(value) is int and value >= 0


def schema_version(service, version):
    if number(version):
        return version
    if service == "postgres" and isinstance(version, str):
        # Server records the migration filename without the .up.sql suffix.
        match = re.fullmatch(r"([0-9]+)(?:_[a-z0-9]+)*", version)
        if match:
            return int(match[1])
    raise ValueError


def validate_state(service, data):
    if not isinstance(data, dict):
        raise TypeError
    version = schema_version(service, data["schema"])
    if service == "postgres":
        if not isinstance(data["installation"], str):
            raise ValueError
        uuid.UUID(data["installation"])
        if not number(data["catalogue_revision"]):
            raise ValueError
        retired = version >= 35
        if data.get("legacy_logs_retired", False) is not retired:
            raise ValueError
        if retired:
            generation = data.get("ownership_generation")
            if version >= 37 or generation is not None:
                if not isinstance(generation, str):
                    raise ValueError
                uuid.UUID(generation)
            return
    else:
        if data["catalogue_revision"] is not None and not number(data["catalogue_revision"]):
            raise ValueError
        epoch = data["transfer_epoch"]
        if (version >= 5 or epoch is not None) and not number(epoch):
            raise ValueError
        if data["installed_run"] is not None and not isinstance(data["installed_run"], str):
            raise ValueError
        if (
            not number(data["extended_receipts"])
            or not number(data["log_receipts"])
            or data["extended_receipts"] > data["log_receipts"]
        ):
            raise ValueError
    if (
        not number(data["sequence"])
        or not number(data["log_receipts"])
        or type(data["is_called"]) is not bool
    ):
        raise ValueError


def publish(folder, manifest):
    payload = (json.dumps(manifest, indent=2, allow_nan=False) + "\n").encode()
    temporary = None
    try:
        with tempfile.NamedTemporaryFile(dir=folder, delete=False) as file:
            temporary = Path(file.name)
            if file.write(payload) != len(payload):
                raise OSError("short write")
            file.flush()
            os.fsync(file.fileno())
        os.replace(temporary, folder / "pair.json")
    except (OSError, KeyboardInterrupt):
        if temporary is not None:
            temporary.unlink(missing_ok=True)
        if (folder / "pair.json").exists():
            raise RuntimeError(
                "publication interrupted; pair.json visible, do not use this pair"
            ) from None
        raise
    try:
        fd = os.open(folder, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    except (OSError, KeyboardInterrupt):
        raise RuntimeError(
            "pair.json visible but directory durability unknown; do not use this pair"
        ) from None


def archive(session, service, path):
    with path.open("x+b") as file:
        session.command(service, "archive", archive=file)
        file.flush()
        os.fsync(file.fileno())
        file.seek(0)
        digest = hashlib.sha256()
        while block := file.read(1024 * 1024):
            session.pump(0)
            digest.update(block)
        if not file.tell():
            raise RuntimeError(f"{service} archive: empty")
    return digest.hexdigest()


def backup(compose, folder):
    phase = "create new backup directory"
    try:
        folder.mkdir(mode=0o700, parents=True, exist_ok=False)
        phase = "backup"
        manifest = {"created": time.time(), "archives": {}, "state": {}}
        with BackupSession(compose) as session:
            session.acquire(
                "route",
                "postgres",
                "SELECT (mode='paused' AND hold_host_deletes AND NOT retention_enabled) AS ok FROM logs_route WHERE singleton",
            )
            session.acquire(
                "transfer",
                "postgres-logs",
                "SELECT paused AS ok FROM logs_transfer_gate WHERE singleton",
            )
            session.acquire(
                "catalog",
                "postgres",
                "SELECT revision>=0 AS ok FROM logs_catalog_version WHERE singleton",
            )
            result = session.command(
                "postgres", "schema", "SELECT to_regclass('public.vm_logs') IS NOT NULL"
            )
            if result not in (b"t\n", b"f\n"):
                raise RuntimeError("postgres schema: invalid answer")
            legacy = result == b"t\n"
            states = state_queries(legacy)
            for service in DATABASES:
                try:
                    state = json.loads(session.command(service, "metadata", states[service]))
                    validate_state(service, state)
                    if (
                        service == "postgres"
                        and (state.get("legacy_logs_retired") is True) == legacy
                    ):
                        raise ValueError
                except (KeyError, ValueError, TypeError):
                    raise RuntimeError(f"{service} metadata: invalid state") from None
                manifest["state"][service] = state
                try:
                    manifest["archives"][service] = archive(
                        session, service, folder / (service + ".tar")
                    )
                except OSError as error:
                    raise RuntimeError(
                        f"{service} archive or checksum: I/O error {error.errno}"
                    ) from None
            session.finish()
        phase = "manifest publication"
        publish(folder, manifest)
    except (OSError, ValueError, KeyboardInterrupt) as error:
        raise RuntimeError(f"{phase}: {type(error).__name__}; do not use this attempt") from None


def restore(compose, folder):
    with contextlib.ExitStack() as stack:
        archives = {}
        try:
            manifest = json.loads((folder / "pair.json").read_text())
            if type(manifest["created"]) not in (int, float) or not math.isfinite(
                manifest["created"]
            ):
                raise ValueError
            for service in DATABASES:
                validate_state(service, manifest["state"][service])
                archive = stack.enter_context((folder / (service + ".tar")).open("rb"))
                if (
                    hashlib.file_digest(archive, "sha256").hexdigest()
                    != manifest["archives"][service]
                ):
                    raise RuntimeError("backup checksum mismatch for " + service)
                if not os.fstat(archive.fileno()).st_size:
                    raise ValueError
                archive.seek(0)
                archives[service] = archive
        except (OSError, KeyError, OverflowError, TypeError, ValueError):
            raise RuntimeError("incomplete or invalid pair manifest or archive") from None
        restore_archives(compose, archives)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("action", choices=["backup", "restore"])
    p.add_argument("--project", required=True)
    p.add_argument("--compose", action="append", required=True)
    p.add_argument("--directory", type=Path, required=True)
    a = p.parse_args()
    command = ["docker", "compose", "-p", a.project]
    for file in a.compose:
        command += ["-f", file]
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    try:
        if a.action == "backup":
            backup(command, a.directory)
        else:
            restore(command, a.directory)
    except RuntimeError as error:
        p.exit(1, f"{error}\n")
