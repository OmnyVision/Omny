"""Check installed Zabbix clients against a running Omny test environment."""

import argparse
import os
import re
import secrets
import subprocess
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path


def client_version(binary, expected):
    output = subprocess.check_output([binary, "-V"], text=True)
    if not re.search(r"(?<![\w.])" + re.escape(expected) + r"(?![\w.])", output.splitlines()[0]):
        raise SystemExit(f"{binary}: expected {expected}, got {output.splitlines()[0]}")
    print(output.splitlines()[0], flush=True)


def verify_history(args, start, agent=None):
    marker = secrets.randbits(52) + 1  # Exactly representable by the float history column.
    subprocess.run(
        [
            "zabbix_sender",
            "-z",
            args.trapper,
            "-p",
            str(args.port),
            "-s",
            args.host,
            "-k",
            "omny.compat.sender",
            "-o",
            str(marker),
        ],
        check=True,
        timeout=15,
    )
    # All three fixture items have float value_type (history table).
    sql = """
    SELECT DISTINCT i.key_ FROM history h
    JOIN items i USING(itemid) JOIN hosts s ON s.hostid=i.hostid
    WHERE s.name=:'host' AND h.clock>=:start AND (
        (i.key_='agent.ping' AND i.type=7 AND h.value=1) OR
        (i.key_='system.localtime[utc]' AND i.type=0 AND h.value BETWEEN :start AND extract(epoch FROM now())+1) OR
        (i.key_='omny.compat.sender' AND h.value=:marker))
    """
    expected = {"omny.compat.sender"}
    if agent is not None:
        expected.update(("agent.ping", "system.localtime[utc]"))
    deadline = time.monotonic() + args.wait
    while True:
        if agent is not None and agent.poll() is not None:
            raise SystemExit(f"agent2 exited with status {agent.returncode}")
        result = subprocess.check_output(
            [
                "psql",
                "-XAt",
                "-v",
                "ON_ERROR_STOP=1",
                "-v",
                f"host={args.host}",
                "-v",
                f"start={start}",
                "-v",
                f"marker={marker}",
            ],
            input=sql,
            text=True,
            timeout=10,
        )
        missing = expected.difference(result.splitlines())
        if not missing:
            print(f"PASS {args.version} {args.trapper}:{args.port} plaintext: {sorted(expected)}")
            break
        if time.monotonic() >= deadline:
            raise SystemExit(f"missing fresh history for {sorted(missing)}")
        time.sleep(1)


def parse_args():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True, help="exact 7.0.x client version")
    parser.add_argument("--host", required=True, help="test host name registered in Omny")
    parser.add_argument("--trapper", required=True, help="server or proxy DNS name")
    parser.add_argument("--port", type=int, default=10051)
    parser.add_argument("--wait", type=int, default=120)
    parser.add_argument(
        "--sender-only", action="store_true", help="verify sender delivery without starting agent2"
    )
    args = parser.parse_args()
    if not re.fullmatch(r"7\.0\.\d+", args.version):
        parser.error("expected a 7.0.x release")
    for value in [args.host, args.trapper]:
        if not re.fullmatch(r"[A-Za-z0-9_.-]+", value):
            parser.error("use a test host and DNS name without whitespace")
    if not os.environ.get("PGDATABASE"):
        parser.error("set PGDATABASE for the Omny test database")
    return args


@contextmanager
def running_agent(args):
    with tempfile.TemporaryDirectory() as temp:
        config = Path(temp) / "agent.conf"
        config.write_text(f"""Hostname={args.host}
Server={args.trapper}
ServerActive={args.trapper}:{args.port}
ListenPort=10050
RefreshActiveChecks=5
BufferSend=1
LogType=console
ControlSocket={temp}/control.sock
PluginSocket={temp}/plugin.sock
PidFile={temp}/agent.pid
UserParameter=omny.compat.sender,echo 0
""")
        start = int(time.time()) + 1
        time.sleep(max(0, start - time.time()))
        agent = subprocess.Popen(["zabbix_agent2", "-f", "-c", str(config)])
        try:
            yield start, agent
        finally:
            agent.terminate()
            try:
                agent.wait(timeout=5)
            except subprocess.TimeoutExpired:
                agent.kill()
                agent.wait()


def main():
    args = parse_args()
    client_version("zabbix_sender", args.version)
    if args.sender_only:
        verify_history(args, int(time.time()))
        return
    client_version("zabbix_agent2", args.version)

    with running_agent(args) as (start, agent):
        verify_history(args, start, agent)


if __name__ == "__main__":
    main()
