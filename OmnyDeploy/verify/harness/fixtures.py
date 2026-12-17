"""Generate disposable credentials, certificates and Compose service definitions."""

import copy
import hashlib
import json
import os
import secrets
import shutil
import socket
import subprocess
from pathlib import Path

from verify.harness.project import (
    DEPLOY,
    output,
    run,
)


def identities(directory, extra=()):
    def openssl(*args):
        run("openssl", *args, cwd=directory, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    openssl(
        "req",
        "-x509",
        "-newkey",
        "rsa:2048",
        "-nodes",
        "-days",
        "1",
        "-subj",
        "/CN=stage2-ca",
        "-addext",
        "basicConstraints=critical,CA:TRUE",
        "-addext",
        "keyUsage=critical,keyCertSign,cRLSign",
        "-keyout",
        "ca.key",
        "-out",
        "ca.crt",
    )
    fingerprints = {}
    for name in ("omny-server", "omny-logs", "agent", "proxy", *extra):
        folder = directory / name
        folder.mkdir()
        shutil.copy(directory / "ca.crt", folder / "ca.crt")
        openssl(
            "req",
            "-new",
            "-newkey",
            "rsa:2048",
            "-nodes",
            "-subj",
            "/CN=" + name,
            "-keyout",
            name + "/tls.key",
            "-out",
            name + ".csr",
        )
        (directory / "extensions").write_text(
            "basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\n"
            + "authorityKeyIdentifier=keyid,issuer\nsubjectAltName=DNS:"
            + name
            + (",IP:127.0.0.1" if name == "omny-logs" else "")
            + "\nextendedKeyUsage=serverAuth,clientAuth\n"
        )
        openssl(
            "x509",
            "-req",
            "-in",
            name + ".csr",
            "-CA",
            "ca.crt",
            "-CAkey",
            "ca.key",
            "-CAcreateserial",
            "-days",
            "1",
            "-extfile",
            "extensions",
            "-out",
            name + "/tls.crt",
        )
        # The enclosing TemporaryDirectory is user-only. Mount only each leaf's directory.
        (folder / "tls.key").chmod(0o444)
        der = subprocess.check_output(
            ["openssl", "x509", "-in", folder / "tls.crt", "-outform", "DER"]
        )
        fingerprints[name] = hashlib.sha256(der).hexdigest()
    return fingerprints


def logs_model(directory, name, ids=None):
    if ids is None:
        ids = identities(directory)
    source = (DEPLOY / "config/omny-server.yaml").read_text()
    source += "\ntls:\n  mode: cert\n  cert_file: /etc/omny/tls/tls.crt\n  key_file: /etc/omny/tls/tls.key\n  ca_file: /etc/omny/tls/ca.crt\n"
    source += f'logs_control_fingerprint: "{ids["omny-logs"]}"\n'
    source += f'proxy_bindings:\n  "{ids["proxy"]}": {{id: 77, name: stage2-proxy}}\n'
    source += "ingest_sources:\n"
    for who in ("agent", "proxy"):
        source += f'  "{ids[who]}": [stage1-main, stage1-other]\n'
    config = directory / "server.yaml"
    config.write_text(source)
    os.environ.update(
        LOGS_SERVER_CONFIG=str(config),
        LOGS_SERVER_TLS_DIR=str(directory / "omny-server"),
        LOGS_TLS_DIR=str(directory / "omny-logs"),
        LOGS_ADAPTER_FINGERPRINT=ids["omny-server"],
        POSTGRES_USER="omny",
        POSTGRES_DB="omny",
    )
    for key in (
        "JWT_SECRET",
        "POSTGRES_PASSWORD",
        "LOGS_ADMIN_PASSWORD",
        "LOGS_READER_PASSWORD",
        "LOGS_MIGRATOR_PASSWORD",
        "LOGS_WRITER_PASSWORD",
    ):
        os.environ[key] = secrets.token_hex(24)
    files = ["docker-compose.yml", "docker-compose.logs.yml", "docker-compose.logs-ingest.yml"]
    args = [part for file in files for part in ("-f", str(DEPLOY / file))]
    config = json.loads(
        output("docker", "compose", "-p", name, *args, "config", "--format", "json")
    )
    services = config["services"]
    ports = {
        "omny-server": [8080, 9090],
        "omny-logs": [8080, 10051, 9090],
        "omny-frontend": [80],
        "postgres": [5432],
        "postgres-logs": [5432],
        "nats": [],
        "logs-migrate": [],
        "logs-writer-role": [],
    }
    for key in list(services):
        if key not in ports:
            del services[key]
            continue
        service = services[key]
        service.pop("container_name", None)
        service["ports"] = [f"127.0.0.1::{port}" for port in ports[key]]
    for key in ("omny-logs", "logs-migrate"):
        services[key]["image"] = "omny-logs:stage2"
    services["omny-server"]["image"] = "omny-server:logs-stage2"
    services["omny-frontend"]["image"] = "omny-frontend:logs-stage1"
    replica = copy.deepcopy(services["omny-logs"])
    replica.pop("ports")
    services["logs-secondary"] = replica
    return config


def logs_port():
    # Keep the advertised address stable through container restarts. Stay
    # below the ephemeral range used by Docker and outgoing test clients.
    for _ in range(100):
        port = 18000 + secrets.randbelow(12000)
        with socket.socket() as sock:
            try:
                sock.bind(("127.0.0.1", port))
            except OSError:
                continue
            return port
    raise RuntimeError("no free test port for Logs")


def configure_adapter(folder: Path, server: dict) -> None:
    server["ports"].append("127.0.0.1::10051")
    server["environment"].update(
        LOGS_FORWARD_RPC="omny-logs:9090", LOGS_FORWARD_HTTP="omny-logs:8080"
    )
    with (folder / "server.yaml").open("a") as f:
        f.write(
            "\nagent_tls:\n  accept:\n    mode: cert\n    cert_file: /etc/omny/tls/tls.crt\n"
            "    key_file: /etc/omny/tls/tls.key\n    ca_file: /etc/omny/tls/ca.crt\n"
        )
