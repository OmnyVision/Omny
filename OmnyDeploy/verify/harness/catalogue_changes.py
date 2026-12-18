"""Measure catalogue convergence with real clients and two independent replicas."""

import secrets
import sqlite3
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from dataclasses import dataclass
from pathlib import Path
from threading import Event, Lock

from verify.harness.catalogue import DirectLogs, lease, wait_for_lease
from verify.harness.clients import AgentFixture
from verify.harness.fixtures import NEW_HOST
from verify.harness.project import Project, request, require, until

_output_lock = Lock()


def report_probe(*fields):
    # Unbuffered print may issue a separate write for each field.
    with _output_lock:
        print(*fields, sep="\t", flush=True)


@dataclass(frozen=True)
class Probe:
    ready_start: float
    ready: int
    get_start: float
    status: int
    get_end: float
    reason: str | None = None
    cursor: int | None = None
    remaining_ms: int | None = None


def availability(samples, end):
    failures = 0
    longest = 0.0
    since = None
    for sample in samples:
        if 503 in (sample.ready, sample.status):
            failures += 1
            if since is None:
                since = sample.ready_start
        elif since is not None:
            longest = max(longest, sample.ready_start - since)
            since = None
    if since is not None:
        longest = max(longest, end - since)
    return failures, longest


def paired_gets(left, right):
    """Match chronological GET starts once, allowing 100 ms of skew."""
    i = j = pairs = joint = 0
    while i < len(left) and j < len(right):
        a, b = left[i], right[j]
        if a.get_start + 0.1 < b.get_start:
            i += 1
        elif b.get_start + 0.1 < a.get_start:
            j += 1
        else:
            pairs += 1
            joint += a.status == b.status == 503
            i += 1
            j += 1
    return pairs, joint, len(left) - pairs, len(right) - pairs


@dataclass
class CatalogueChanges:
    project: Project
    folder: Path
    logs: DirectLogs

    def first_delivery(self):
        p = self.project
        p.connect()
        url = p.url("omny-logs", 8080)
        child = self.folder / "arrival"
        child.mkdir()
        (child / "omny-agent").symlink_to(self.folder / "omny-agent")
        (child / "agent").symlink_to(self.folder / "agent", target_is_directory=True)
        agent = AgentFixture(p, child, child / "arrival.log", self.logs.address, autonomous=False)
        agent.config.update(Hostname=NEW_HOST, Server="127.0.0.1")
        until(lambda: lease(url).get("remaining_ms", 0) > 45000, 60)
        p.compose("stop", "relay")
        host, _ = p.host_item(NEW_HOST, "agent.ping", 7)
        client = DirectLogs(p, self.logs.address, host, self.folder / "agent", NEW_HOST)
        key = secrets.token_hex(16)
        row = {
            "sample_id": key,
            "host": NEW_HOST,
            "source": "fixture",
            "message": "first-manual",
            "clock": int(time.time()),
        }
        ack = client.send(row)
        require(ack["status"] == "retry" and ack["reason"] == "host_unconfirmed", str(ack))
        with agent.start():
            until(lambda: agent.rows("cursor"), 15, interval=0.2)
            agent.source.write_text("first-outbox\n")

            def attempted():
                require(not agent.rows("rejected"), "terminal refusal before sync")
                with closing(sqlite3.connect(agent.database)) as db:
                    return db.execute(
                        "SELECT id FROM queue JOIN attempts USING(id) WHERE kind='log data' AND n>=2"
                    ).fetchone()

            (original,) = until(attempted, 25, interval=0.2)
            require(lease(url)["trusted"], "lease expired before observation")
            ids = f"sample_id IN ('{key}','{original}')"
            require(
                p.logs_sql(f"SELECT count(*) FROM log_receipts WHERE {ids}") == "0", "early receipt"
            )
            p.up("relay")
            until(lambda: client.send(row)["status"] == "stored", 60)
            until(lambda: not agent.queued_logs(), 90)
            require(not agent.rows("rejected"), "terminal refusal after sync")
            actual = p.logs_sql(
                f"SELECT sample_id FROM vm_logs JOIN log_receipts USING(sample_id) WHERE {ids} AND hostid={host}"
            )
            require(
                sorted(actual.splitlines()) == sorted([key, original]),
                "lost or duplicated delivery",
            )
        print("Catalogue lag manual and Agent replay PASS", flush=True)

    def sample(self, name, url, done):
        samples = []
        while not done.is_set():
            tick = time.monotonic()
            try:
                ready = request(url, "/readyz")[0]
                start = time.monotonic()
                status = self.logs.page(url)[0]
                end = time.monotonic()
                state = lease(url)
            except Exception as exc:
                report_probe(f"Catalogue {name} tick={tick} error={type(exc).__name__}")
                raise
            probe = Probe(
                tick,
                ready,
                start,
                status,
                end,
                state.get("reason"),
                state.get("cursor"),
                state.get("remaining_ms"),
            )
            samples.append(probe)
            report_probe(
                "Probe",
                name,
                tick,
                ready,
                start,
                status,
                end,
                probe.reason,
                probe.cursor,
                probe.remaining_ms,
            )
            require(ready in (200, 503) and status in (200, 503), "unexpected catalogue response")
            done.wait(max(0, 0.2 - (time.monotonic() - tick)))
        failures, longest = availability(samples, time.monotonic())
        total = len(samples)
        refused = sum(s.status == 503 for s in samples)
        report_probe(
            f"Catalogue {name} samples={total} unavailable={failures} longest={longest:.3f}s GET503={refused}/{total}",
        )
        require(
            total >= 250 and longest < 5 and failures < total / 2,
            "catalogue convergence budget exceeded",
        )
        return samples

    def measure(self):
        p = self.project
        names = ("omny-logs", "logs-secondary")
        urls = [p.url(name, 8080) for name in names]
        for url in urls:
            wait_for_lease(url)
        done = Event()

        def mutate():
            p.sql("INSERT INTO hosts(name) VALUES('catalogue-churn')")
            p.sql("DELETE FROM hosts WHERE name='catalogue-churn'")

        with ThreadPoolExecutor(max_workers=2) as pool:
            probes = [
                pool.submit(self.sample, name, url, done)
                for name, url in zip(names, urls, strict=True)
            ]
            try:
                end = time.monotonic() + 60
                while time.monotonic() < end:
                    tick = time.monotonic()
                    mutate()
                    time.sleep(max(0, min(end, tick + 1) - time.monotonic()))
            finally:
                done.set()
            pairs, joint, left, right = paired_gets(*(probe.result() for probe in probes))
            ratio = f"{joint / pairs:.2%}" if pairs else "N/A"
            print(
                f"Catalogue GET pairs={pairs} joint503={joint} ratio={ratio} unmatched={left}/{right}",
                flush=True,
            )
            require(pairs > 0, "no comparable GET probes")
        for url in urls:
            wait_for_lease(url)
        # Hold issuance, but allow Changes to commit the new cursor first.
        with p.block_writes("logs_access_authority", logs=False):
            mutate()
            cursor = p.sql("SELECT revision FROM logs_catalog_version")
            until(lambda: p.logs_sql("SELECT revision FROM logs_sync") == cursor, 15)
            p.compose("stop", "relay")
        for name, url in zip(names, urls, strict=True):
            state = lease(url)
            ready = request(url, "/readyz")[0]
            status = self.logs.page(url)[0]
            print(
                f"Relay cut {name} ready={ready} GET={status} cursor={state.get('cursor')} remaining_ms={state.get('remaining_ms')} reason={state.get('reason')}",
                flush=True,
            )
            require(
                ready == 503 and status == 503 and state.get("remaining_ms", 0) > 0,
                "stale access after catalogue change",
            )
        start = time.monotonic()
        p.up("relay")
        for url in urls:
            state = wait_for_lease(url, timeout=10)
            require(
                str(state["cursor"]) == cursor and self.logs.page(url)[0] == 200, "failed recovery"
            )
        print(
            f"Catalogue relay restored cursor={cursor} recovery={time.monotonic() - start:.3f}s PASS",
            flush=True,
        )
