"""Generate disposable credentials, certificates and Compose service definitions."""

import copy
import hashlib
import json
import os
import re
import secrets
import shutil
import socket
import ssl
import subprocess
from dataclasses import dataclass
from pathlib import Path

from verify.harness.project import (
    DEPLOY,
    output,
    require,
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


NEW_HOST = "catalogue-arrival"
AUTONOMY_HOSTS = ("stage1-main", "stage1-other", "stage1-delete", NEW_HOST)


@dataclass(frozen=True)
class LogServer:
    ids: dict[str, str]
    agent: str = "agent"
    hosts: tuple[str, ...] = ("stage1-main", "stage1-other")
    proxy: bool = True
    second_proxy: bool = False
    proxy_address: str = ""
    agent_address: str = ""
    epoch: int = 0
    separate: bool = False

    @classmethod
    def from_certificates(cls, folder, **options):
        def fingerprint(name):
            pem = (folder / name / "tls.crt").read_text()
            return hashlib.sha256(ssl.PEM_cert_to_DER_cert(pem)).hexdigest()

        return cls({name: fingerprint(name) for name in ("omny-logs", "agent", "proxy")}, **options)

    def write(self, folder):
        tls = "  mode: cert\n  cert_file: /etc/omny/tls/tls.crt\n  key_file: /etc/omny/tls/tls.key\n  ca_file: /etc/omny/tls/ca.crt\n"
        source = (DEPLOY / "config/omny-server.yaml").read_text() + "\ntls:\n" + tls
        source += f'logs_control_fingerprint: "{self.ids["omny-logs"]}"\n'
        bindings = []
        if self.proxy:
            suffix = f', logs_address: "{self.proxy_address}"' if self.proxy_address else ""
            bindings.append(f'  "{self.ids["proxy"]}": {{id: 77, name: stage2-proxy{suffix}}}\n')
        if self.second_proxy:
            bindings.append(f'  "{self.ids["proxy-q"]}": {{id: 88, name: proxy-q}}\n')
        if bindings:
            source += "proxy_bindings:\n" + "".join(bindings)
        require(
            all(re.fullmatch("[a-z0-9-]+", name) for name in self.hosts), "invalid fixture host"
        )
        source += f'ingest_sources:\n  "{self.ids[self.agent]}": [{", ".join(self.hosts)}]\n'
        for enabled, key in ((self.proxy, "proxy"), (self.second_proxy, "proxy-q")):
            if enabled:
                source += f'  "{self.ids[key]}": [stage1-main, stage1-other]\n'
        if self.epoch:
            source += f"logs_access_epoch: {self.epoch}\n"
        if self.separate:
            source += 'logs_control_listen: ":9091"\nlogs_tls:\n' + tls
        if self.agent_address:
            source += "agent_logs_addresses:\n"
            for name in self.hosts:
                if name not in ("stage1-main", "stage1-delete"):
                    source += f'  {name}: "{self.agent_address}"\n'
            source += "agent_tls:\n  accept:\n" + "".join(
                f"  {line}\n" for line in tls.splitlines()
            )
        (folder / "server.yaml").write_text(source)


def logs_model(directory, name, ids=None):
    if ids is None:
        ids = identities(directory)
    LogServer(ids).write(directory)
    config = directory / "server.yaml"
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
