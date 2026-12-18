"""Observe validated replies in a disposable test build, never in production."""

import base64
import json
import threading
import time
import uuid
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import ClassVar

from verify.harness.project import ROOT, require, until


def observe_proxy(folder):
    # Go's overlay keeps the checkout intact and only observes responses after
    # normal validation and persistence. No request, payload or credential is logged.
    source = ROOT / "OmnyProxy/internal/proxy/proxy.go"
    marker = "applied, err := p.spool.ApplyResults(part, ack)"
    code = source.read_text()
    require(code.count(marker) == 1, "proxy response observation point changed")
    instrumented = folder / "observe.go"
    instrumented.write_text(
        code.replace(
            marker,
            marker
            + r"""
    if err == nil {
        for _, result := range ack.Results {
            fmt.Printf("IS34 %s %t %s %s\n", result.SampleId, part.IsLogs(), result.Status.String(), result.Reason)
        }
    }""",
        )
    )
    overlay = folder / "observe.json"
    overlay.write_text(json.dumps({"Replace": {str(source): str(instrumented)}}))
    return ["-overlay", str(overlay)]


def assert_receipts(project, expected):
    # Only fixture IDs, never interpolate arbitrary input into SQL.
    require(all(key.replace("-", "").isalnum() for key in expected), "unexpected fixture ID")
    ids = ",".join("'" + key + "'" for key in expected)
    owners = project.sql(
        f"SELECT sample_id,kind FROM sample_owners WHERE sample_id IN ({ids}) ORDER BY 1"
    )
    require(
        owners.splitlines() == [key + "|" + expected[key] for key in sorted(expected)],
        "wrong owners",
    )
    for kind, table in [("metric", "ingest_receipts"), ("vm_log", "log_receipts")]:
        sql = f"SELECT sample_id FROM {table} WHERE sample_id IN ({ids}) ORDER BY 1"
        actual = project.sql(sql) if kind == "metric" else project.logs_sql(sql)
        require(
            actual.splitlines() == sorted(key for key in expected if expected[key] == kind),
            f"{table} identity mismatch",
        )


class AckJournal:
    """Track complete final replies by sample and kind across spool flushes."""

    KINDS: ClassVar[dict[str, str]] = {"true": "vm_log", "false": "metric"}

    def __init__(self, path: Path, cases, reserved: str):
        self.path = path
        self.reserved = reserved
        self.terminal = {key: {} for key in cases}

    def record(self, line: bytes) -> None:
        if not line.startswith(b"IS34 "):
            return
        _, key, is_log, state, reason = line.decode().split(" ", 4)
        require(key != self.reserved, "reserved ID forwarded")
        if key not in self.terminal or state == "retry":
            return
        result = (state, reason)
        previous = self.terminal[key].setdefault(self.KINDS[is_log], result)
        require(previous == result, "non-idempotent terminal response")

    def read_complete(self):
        try:
            data = self.path.read_bytes()
        except FileNotFoundError:
            return None
        # The overlay prints after releasing the spool lock. Split in bytes
        # so even a partial UTF-8 character cannot complete a response.
        complete, _, tail = data.rpartition(b"\n")
        for record in complete.splitlines():
            self.record(record)
        if not tail and not self.missing():
            return self.terminal
        return None

    def missing(self):
        return [
            (key, kind)
            for key, results in self.terminal.items()
            for kind in self.KINDS.values()
            if kind not in results
        ]

    def wait(self, status):
        def drained():
            if status().get("queue") == 0:
                return self.read_complete()

        try:
            return until(drained)
        except TimeoutError as exc:
            raise TimeoutError(
                f"proxy ACK journal incomplete, missing pairs {self.missing()}"
            ) from exc


def legacy_proxy_contract(project, folder, tcp, status, line, lost):
    """The legacy wire ACK accepts custody. Only a receiver can finalize a type."""
    log, metric = "log data", "agent data"
    cases = {
        "proxy-log-first": [log, metric],
        "proxy-metric-first": [metric, log],
        "proxy-concurrent": [log, metric],
        "proxy-lost": [log, metric],
    }
    reserved = "ol1:" + "a" * 32 + ":" + "b" * 32 + ":" + "c" * 64

    def submit(key, kind, barrier=None):
        fields = (
            {"source": "test", "message": "test"}
            if kind == log
            else {"key": "stage1-metric", "value": "7"}
        )
        row = (
            lost
            if key == "proxy-lost" and kind == log
            else dict(sample_id=key, clock=int(time.time()), **fields)
        )
        if barrier:
            barrier.wait(timeout=5)
        batch_id = uuid.uuid4().hex
        ack = line(
            tcp, {"request": kind, "host": "stage1-main", "batch_id": batch_id, "data": [row]}
        )
        if key == reserved:
            require(
                ack.get("response") == "failed" and not ack.get("results"), "extended ID admitted"
            )
            return "failed"
        require(
            ack.get("batch_id") == batch_id
            and ack.get("results") == [{"sample_id": key, "status": "stored"}],
            f"legacy custody mismatch {key} {kind}: {ack}",
        )
        return "stored"

    for kind in (log, metric):
        print("ol1 custody", kind, submit(reserved, kind), flush=True)
    for key, order in cases.items():
        if key == "proxy-concurrent":
            barrier = threading.Barrier(2)
            with ThreadPoolExecutor(max_workers=2) as pool:
                futures = {kind: pool.submit(submit, key, kind, barrier) for kind in order}
                custody = {kind: job.result() for kind, job in futures.items()}
        else:
            first, second = order
            custody = {first: submit(key, first)}
            # Make the two serial cases exercise opposite storage winners,
            # independent of which segment Proxy flushes first.
            query, table = (
                (project.logs_sql, "log_receipts")
                if first == log
                else (project.sql, "ingest_receipts")
            )
            sql = f"SELECT count(*) FROM {table} WHERE sample_id='{key}'"
            until(lambda query=query, sql=sql: query(sql) == "1")
            custody[second] = submit(key, second)
        print("Legacy spool custody", key, custody, flush=True)

    terminal = AckJournal(folder / "proxy-acks", cases, reserved).wait(status)

    rejected = {key: [] for key in cases}
    for path in (folder / "spool.dat.segments").glob("*.reject"):
        entry = json.loads(path.read_bytes())
        raw = json.loads(base64.b64decode(entry["Raw"], validate=True))
        key = raw["sample"]["sample_id"]
        require(key in cases, "unexpected rejected ID")
        rejected[key].append(("vm_log" if raw.get("log") else "metric", entry["Reason"]))
    expected = {}
    for key, results in terminal.items():
        winners = [k for k, result in results.items() if result == ("stored", "")]
        require(len(winners) == 1, f"{key} terminal ACKs {results}")
        winner = expected[key] = winners[0]
        if key != "proxy-concurrent":
            require(
                winner == ("vm_log" if cases[key][0] == log else "metric"),
                "changed committed owner",
            )
        loser = "metric" if winner == "vm_log" else "vm_log"
        require(
            results.get(loser) == ("rejected", "sample_id_conflict"),
            f"{key} missing conflict {results}",
        )
        require(
            rejected[key] == [(loser, "sample_id_conflict")],
            f"{key} rejection journal {rejected[key]}",
        )
        print("Terminal ACKs", key, results, "rejected spool", rejected[key], flush=True)
    assert_receipts(project, expected)
