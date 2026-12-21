"""Compose stand-in for subprocess tests. All coordination is confined to a temporary directory."""

import json
import os
import re
import signal
import sys
import time
from pathlib import Path

ROOT = Path.cwd()
ROLES = ("route", "transfer", "catalog")


def record(event):
    with (ROOT / "events").open("a") as out:
        print(event, file=out)
    (ROOT / event).touch()


def wait_for(event):
    deadline = time.monotonic() + 8
    while not (ROOT / event).exists():
        if time.monotonic() > deadline:
            sys.exit(77)
        time.sleep(0.01)


def state(service, retired):
    data = {
        "catalogue_revision": 17,
        "schema": 3,
        "sequence": 1,
        "is_called": True,
        "log_receipts": 0,
    }
    if service == "postgres-logs":
        return dict(data, installed_run=None, transfer_epoch=None, extended_receipts=0)
    data.update(installation="81245994-1e99-4c1d-9a7e-420ef917c553", schema=34)
    if retired:
        for key in ("sequence", "is_called", "log_receipts"):
            del data[key]
        data.update(
            schema="00037_log_id_ownership",
            legacy_logs_retired=True,
            ownership_generation="3d2c4cd2-a836-49d2-a76a-ab1b46c39e0e",
        )
    return data


def gate(role, fault):
    first = None
    for sql in sys.stdin:
        match = re.search(r"'(" + role + r"_(\w+?)_[a-f0-9]+)'", sql)
        if not match:
            continue
        token, phase = match.groups()
        record(role + "." + phase)
        if role == "transfer" and fault == "route.exit.transfer.acquire.0":
            wait_for("resume")
        if phase == "acquire":
            assert "FOR SHARE" in sql and "COALESCE" in sql
        if phase == "release":
            assert "ROLLBACK" in sql
        pid = os.getpid()
        answer = f"{token}|{pid}"
        if phase != "release":
            answer += "|123"
        if phase == "acquire":
            answer += "|t"
            first = answer
        if fault.startswith(role + "." + phase + "."):
            action = fault.split(".")[-1]
            if action in ("0", "9"):
                sys.exit(int(action))
            if action == "false":
                answer = answer[:-1] + "f"
            if action == "null":
                answer = answer[:-1]
            if action == "wrong":
                answer = "old" + answer
            if action == "pid":
                answer = answer.replace(f"|{pid}", "|99999999")
            if action == "xid":
                answer = answer.replace("|123", "|124")
            if action == "repeat":
                answer = first
            if action == "extra":
                answer += "\nextra"
            if action == "large":
                answer = "s" * 100000
            if action == "stderr":
                sys.stderr.write("PRIVATE_MARKER" * 100000)
                sys.exit(9)
            if action == "partial":
                print(answer, end="", flush=True)
            if action in ("partial", "silent", "hold"):
                wait_for("resume")
            if action == "closed":
                sys.stdin.close()
                print(answer, flush=True)
                wait_for("resume")
        if phase == "final" and role == "catalog" and fault == "ordered":
            wait_for("route.final")
            wait_for("transfer.final")
            assert not (ROOT / "pair/pair.json").exists()
            assert not list(ROOT.glob("*.release"))
            record("all-final")
        if phase == "final" and role == "catalog" and fault == "lose-final":
            wait_for("resume")
        print(answer, flush=True)
        if phase == "acquire" and fault.startswith(role + ".exit."):
            event, code = fault.split(".", 2)[2].rsplit(".", 1)
            wait_for(event)
            record(f"exit-{role}-{code}")
            sys.exit(int(code))
        if phase == "final" and fault == "lose-final" and role == "route":
            wait_for("catalog.final")
            sys.exit(0)
    record(role + ".closed")
    if fault == role + ".close9":
        sys.exit(9)
    if fault == role + ".hang":
        signal.signal(signal.SIGTERM, signal.SIG_IGN)
        wait_for("resume")


def main():
    job = "exec"
    service = sys.argv[sys.argv.index(job) + 2]
    fault = (ROOT / "fault").read_text()
    record("pid-" + str(os.getpid()))
    command = " ".join(sys.argv)
    role = re.search(r"omny_pair_[0-9a-f]+_(route|catalog|transfer)\b", command)
    if role:
        gate(role[1], fault)
        return
    if "pg_basebackup" in command:
        event = "first" if service == "postgres" else "second"
        if fault == event + ".empty":
            return
        sys.stdout.buffer.write(service.encode() + b"\x00\xff")
        sys.stdout.flush()
        record(event)
        if fault == event + ".error":
            sys.exit(9)
        if fault == event + ".hold" or ".exit." + event + "." in fault:
            wait_for("resume")
        if event == "second" and fault == "slow":
            wait_for("route.ping")
            for _ in range(10):
                sys.stdout.buffer.write(b"slow")
                sys.stdout.flush()
                time.sleep(0.05)
        record(event + "-done")
        return
    event = "schema" if "to_regclass" in command else service
    record(event)
    if ".exit." + event + "." in fault or fault == event + ".hold":
        wait_for("resume")
    if fault == event + ".error":
        sys.exit(9)
    if fault == event + ".bad":
        print("PRIVATE_MARKER")
    elif event == "schema":
        print("f" if fault.startswith("retired") else "t")
    else:
        data = state(service, fault.startswith("retired"))
        if fault == "retired.null" and service == "postgres":
            data["ownership_generation"] = None
        if fault == "epoch.null" and service == "postgres-logs":
            data["schema"] = 5
        print(json.dumps({} if fault == event + ".missing" else data))


if __name__ == "__main__":
    main()
