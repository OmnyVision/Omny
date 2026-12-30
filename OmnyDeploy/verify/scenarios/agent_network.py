"""Exercise the shipped agent in a disposable Compose project on a test daemon."""

import json
import os
import secrets
import shutil
import socket
import socketserver
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.request import urlopen


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


class ActivePeer(socketserver.StreamRequestHandler):
    def handle(self):
        message = json.loads(self.rfile.readline(65536))
        require(message["host"] == "omny-self", "wrong recipient")
        reply = {"response": "success"}
        if message["request"] == "active checks":
            reply.update(supports_sample_results=True,
                         data=[{"itemid": 1, "key": "agent.ping", "delay": "1s"}])
        else:
            require(message["request"] == "agent data", "unexpected request")
            results = []
            for item in message["data"]:
                require(item["key"] == "agent.ping" and item["value"] == "1", "active check")
                results.append({"sample_id": item["sample_id"], "status": "stored"})
            reply.update(batch_id=message["batch_id"], results=results)
        self.wfile.write(json.dumps(reply).encode() + b"\n")


def ping(host):
    with socket.create_connection((host, 10050), timeout=3) as client:
        client.sendall(b'{"request":"agent.ping"}\n')
        return client.makefile("rb").readline(4096)


def probe(role, address):
    if role == "default":
        for port in (10050, 10055):
            try:
                connection = socket.create_connection((address, port), timeout=2)
            except OSError:
                continue
            connection.close()
            raise RuntimeError(f"default reached {port}")
        return
    deadline = time.monotonic() + 10
    while True:
        with urlopen("http://omny-self:10055/status", timeout=3) as response:
            status = json.load(response)
            if response.status == 200 and status["delivery"] == "ready" and status["metrics"]["last_ack"]:
                break
        require(time.monotonic() < deadline, "missing active ping acknowledgement")
        time.sleep(0.1)
    if role == "trusted":
        require(json.loads(ping("omny-self")) == {"response": "1"}, "passive check")
    else:
        try:
            require(not ping("omny-self"), "unlisted peer got a reply")
        except ConnectionResetError:
            pass


def verify():
    deploy = Path(__file__).resolve().parents[2]
    name = "agentnet" + secrets.token_hex(8)
    env = dict(os.environ, COMPOSE_DISABLE_ENV_FILE="1", POSTGRES_PASSWORD=secrets.token_hex(24),
               JWT_SECRET=secrets.token_hex(32))
    for key in ("COMPOSE_FILE", "COMPOSE_PROFILES", "COMPOSE_PROJECT_NAME"):
        env.pop(key, None)

    with tempfile.TemporaryDirectory() as temp:
        folder = Path(temp).resolve()

        def run(*args, timeout=30):
            return subprocess.check_output(args, cwd=folder, env=env, text=True, timeout=timeout)

        model = json.loads(run("docker", "compose", "-p", name, "-f",
                               str(deploy / "docker-compose.yml"), "config", "--format", "json"))
        agent = model["services"]["omny-agent"]
        require(not agent.get("ports"), "published agent")
        agent["image"] = f"{name}:test"
        agent["depends_on"] = {"omny-server": {"condition": "service_healthy"}}
        (folder / "logs").mkdir()
        shutil.copy2(deploy / "config/omny-agent.yaml", folder / "agent.yaml")
        shutil.copy2(__file__, folder / "probe.py")
        for mount in agent["volumes"]:
            if mount["type"] == "bind":
                mount["source"] = str(folder / {
                    "/var/log": "logs", "/etc/omny/omny-agent.yaml": "agent.yaml",
                }[mount["target"]])

        def client(networks, command):
            return dict(image="python:3.13-alpine", networks=networks, command=command,
                        volumes=["./probe.py:/probe.py:ro"])

        peer = client(model["services"]["omny-server"]["networks"], ["python", "/probe.py", "peer"])
        peer["healthcheck"] = dict(test=["CMD", "test", "-f", "/tmp/ready"], interval="1s",
                                   timeout="2s", retries=15)
        model["services"] = {
            "omny-agent": agent,
            "omny-server": peer,
            "neighbor": client(["default"], ["sleep", "300"]),
            "unlisted": client(["monitoring"], ["sleep", "300"]),
        }
        model["volumes"] = {"agent-data": {}}
        file = folder / "compose.json"
        file.write_text(json.dumps(model))
        compose = ["docker", "compose", "-p", name, "-f", str(file)]
        try:
            run(*compose, "up", "--build", "--wait", "--wait-timeout", "65", timeout=600)
            cid = run(*compose, "ps", "-q", "omny-agent").strip()
            meta = json.loads(run("docker", "inspect", cid))[0]
            require(not meta["HostConfig"]["PortBindings"], "host binding")
            ip = meta["NetworkSettings"]["Networks"][name + "_monitoring"]["IPAddress"]
            require(ip, "agent address")
            ready = run(*compose, "exec", "-T", "omny-agent", "wget", "-qO-",
                        "http://localhost:10055/readyz")
            require(json.loads(ready)["status"] == "ready", "local readiness")
            for service, role in (("omny-server", "trusted"), ("unlisted", "unlisted"),
                                  ("neighbor", "default")):
                run(*compose, "exec", "-T", service, "python", "/probe.py", role, ip)
                print(role, "PASS")
        finally:
            run(*compose, "down", "-v", "--timeout", "8", timeout=60)
            images = run("docker", "image", "ls", "-q", agent["image"])
            if images.strip():
                run("docker", "image", "rm", "--no-prune", agent["image"])


if __name__ == "__main__":
    if len(sys.argv) == 1:
        verify()
    elif sys.argv[1] == "peer":
        with socketserver.ThreadingTCPServer(("0.0.0.0", 10051), ActivePeer) as server:
            Path("/tmp/ready").touch()
            server.serve_forever()
    else:
        probe(*sys.argv[1:])
