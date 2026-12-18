"""Measure catalogue convergence with real clients and two independent replicas."""

import secrets
import sqlite3
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from dataclasses import dataclass
from pathlib import Path
from threading import Event

from verify.harness.catalogue import DirectLogs, lease, wait_for_lease
from verify.harness.clients import AgentFixture
from verify.harness.fixtures import NEW_HOST
from verify.harness.project import Project, request, require, until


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

    def sample(self, url, done):
        start = time.monotonic()
        failures = total = 0
        longest = 0
        since = None
        last = None
        while not done.is_set():
            tick = time.monotonic()
            ready = request(url, "/readyz")[0]
            status = self.logs.page(url)[0]
            state = lease(url)
            require(ready in (200, 503) and status in (200, 503), "unexpected catalogue response")
            total += 1
            if 503 in (ready, status):
                failures += 1
                since = since or tick
                last = (state.get("reason"), state.get("cursor"), state.get("remaining_ms"))
            elif since:
                longest = max(longest, tick - since)
                since = None
            done.wait(max(0, 0.2 - (time.monotonic() - tick)))
        if since:
            longest = max(longest, time.monotonic() - since)
        print(
            f"Catalogue B samples={total} unavailable={failures} longest={longest:.3f}s last_fence={last} elapsed={time.monotonic() - start:.1f}s",
            flush=True,
        )
        require(
            total >= 250 and longest < 5 and failures < total / 2,
            "catalogue convergence budget exceeded",
        )

    def measure(self):
        p = self.project
        urls = [p.url(name, 8080) for name in ("omny-logs", "logs-secondary")]
        for url in urls:
            wait_for_lease(url)
        done = Event()

        def mutate():
            p.sql("INSERT INTO hosts(name) VALUES('catalogue-churn')")
            p.sql("DELETE FROM hosts WHERE name='catalogue-churn'")

        with ThreadPoolExecutor(max_workers=2) as pool:
            probes = [pool.submit(self.sample, url, done) for url in urls]
            try:
                end = time.monotonic() + 60
                while time.monotonic() < end:
                    mutate()
                    time.sleep(1)
            finally:
                done.set()
            for probe in probes:
                probe.result()
        for url in urls:
            wait_for_lease(url)
        # Hold issuance, but allow Changes to commit the new cursor first.
        with p.block_writes("logs_access_authority", logs=False):
            mutate()
            cursor = p.sql("SELECT revision FROM logs_catalog_version")
            until(lambda: p.logs_sql("SELECT revision FROM logs_sync") == cursor, 15)
            p.compose("stop", "relay")
        for url in urls:
            require(
                request(url, "/readyz")[0] == 503 and self.logs.page(url)[0] == 503,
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
