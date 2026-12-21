"""Loss of a real, identified PostgreSQL transaction in a disposable source."""

import contextlib
import json
import re
import select
import subprocess
import sys
import time

from backup.backup_session import BackupSession
from backup.logs_pair import state_queries
from verify.harness.project import require, verify_after

LOCKS = {
    "route": ("postgres", "logs_route"),
    "transfer": ("postgres-logs", "logs_transfer_gate"),
    "catalog": ("postgres", "logs_catalog_version"),
}
# The test alone slows down the second stream. Its progress must be observed
# on the server both before the checks and immediately before the interruption.
COPY = """
import json,sys
from pathlib import Path
from backup import backup_session as sessions, logs_pair
start=sessions.BackupSession.start
def limited(self,service,label,command,*args,**kwargs):
    if label=="archive" and service=="postgres-logs":
        command=command.replace("--checkpoint=fast","--checkpoint=fast --max-rate=2048")
        print(self.name,flush=True)
    return start(self,service,label,command,*args,**kwargs)
sessions.BackupSession.start=limited
try:
    logs_pair.backup(json.loads(sys.argv[1]),Path(sys.argv[2]))
except RuntimeError as error:
    print(error,flush=True)
    sys.exit(1)
"""


@contextlib.contextmanager
def process(args, *, diagnostics=False):
    child = subprocess.Popen(
        args,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT if diagnostics else subprocess.DEVNULL,
        text=True,
    )

    def close():
        child.stdin.close()
        child.stdout.close()
        for action in (None, child.terminate, child.kill):
            if action and child.poll() is None:
                action()
            try:
                child.wait(timeout=10)
                break
            except subprocess.TimeoutExpired:
                continue
        else:
            raise RuntimeError("test process did not stop")

    with verify_after(close):
        yield child


def response(child):
    require(select.select([child.stdout], [], [], 60)[0], "backup test response timeout")
    return child.stdout.readline().strip()


def metadata(src):
    return {db: json.loads(src.sql(db, q)) for db, q in state_queries(True).items()}


def released(src):
    deadline = time.monotonic() + 35
    for db in ("postgres", "postgres-logs"):
        while (
            src.sql(
                db,
                """SELECT (SELECT count(*) FROM pg_stat_progress_basebackup)
                + (SELECT count(*) FROM pg_stat_activity WHERE application_name LIKE 'omny_pair_%')""",
            )
            != "0"
        ):
            require(time.monotonic() < deadline, f"{db}: backup session still present")
            time.sleep(0.2)
    for service, table in LOCKS.values():
        require(
            src.sql(
                service,
                f"BEGIN; SELECT 1 FROM {table} WHERE singleton FOR UPDATE NOWAIT; ROLLBACK;",
            )
            == "1",
            f"{table}: lock leaked",
        )


def terminate_gate(src, role, name):
    service, _ = LOCKS[role]
    predicate = f"""datname=current_database() AND usename=current_user
          AND application_name='{name}_{role}' AND xact_start IS NOT NULL
          AND backend_type='client backend'"""
    identity = src.sql(
        service,
        f"""SELECT pid,extract(epoch from backend_start),
            extract(epoch from xact_start),backend_xid FROM pg_stat_activity WHERE {predicate}""",
    )
    require(
        re.fullmatch(r"[0-9]+\|[0-9.]+\|[0-9.]+\|[0-9]+", identity),
        f"{role}: expected one transaction",
    )
    pid, start, xact, xid = identity.split("|")
    result = src.sql(
        service,
        f"""WITH candidates AS MATERIALIZED
        (SELECT * FROM pg_stat_activity WHERE {predicate})
        SELECT pg_terminate_backend(pid) FROM candidates WHERE (SELECT count(*) FROM candidates)=1
        AND pid={pid} AND extract(epoch from backend_start)={start}
        AND extract(epoch from xact_start)={xact} AND backend_xid::text='{xid}'""",
    )
    require(result == "t", f"{role}: termination refused")
    return pid, xid


def interrupt(src, initial, role, pair):
    args = [sys.executable, "-c", COPY, json.dumps(src.compose), str(pair)]
    with process(args) as child:
        name = response(child)
        require(
            re.fullmatch("omny_pair_[0-9a-f]{16}", name),
            f"{role}: second archive not started: {name[:160]}",
        )
        stream = pair / "postgres-logs.tar"
        progress = "SELECT count(*) FROM pg_stat_progress_basebackup"
        deadline = time.monotonic() + 15
        while not stream.stat().st_size:
            require(child.poll() is None and time.monotonic() < deadline, "no second archive bytes")
            time.sleep(0.05)
        require(src.sql("postgres-logs", progress) == "1", "missing active second archive")
        for db, locked in LOCKS.values():
            src.sql(
                db,
                f"""DO $$ BEGIN
                PERFORM 1 FROM {locked} WHERE singleton FOR UPDATE NOWAIT;
                RAISE EXCEPTION 'missing row lock';
                EXCEPTION WHEN lock_not_available THEN NULL;
                END $$;""",
            )
        require(src.snapshot() == initial, "source changed before interrupt")
        require(
            src.sql("postgres-logs", progress) == "1" and child.poll() is None,
            "second copy ended before interruption",
        )
        began = time.monotonic()
        pid, xid = terminate_gate(src, role, name)
        require(child.wait(timeout=40) == 1, "backup unexpectedly completed")
        error = child.stdout.read(512)
        require(role in error, f"{role}: unrelated failure: {error}")
        elapsed = time.monotonic() - began
        size = stream.stat().st_size
    released(src)
    require(stream.stat().st_size == size, "archive still growing")
    print(
        f"{role} pid={pid} xid={xid} partial={size} refused={elapsed:.2f}s released={time.monotonic() - began:.2f}s",
        flush=True,
    )


@contextlib.contextmanager
def conflict(src, statement):
    with process(
        [
            *src.compose,
            "exec",
            "-T",
            "postgres",
            "psql",
            "-XqAtw",
            "-v",
            "ON_ERROR_STOP=1",
            "-U",
            "omny",
            "-d",
            "omny",
        ]
    ) as owner:

        def rollback():
            owner.stdin.write("ROLLBACK; SELECT 'free';\n")
            owner.stdin.flush()
            require(response(owner) == "free", "competitor rollback failed")

        with verify_after(rollback):
            owner.stdin.write(f"BEGIN; {statement};\n")
            owner.stdin.flush()
            result = response(owner)
            require(re.fullmatch(r"held\|[0-9]+", result), "competitor not ready")
            yield int(result.split("|")[1])


def blocked_metadata(src, initial, mode, pair):
    require(src.snapshot() == initial, "changed fixture before metadata conflict")
    with conflict(
        src, "LOCK TABLE ingest_receipts IN ACCESS EXCLUSIVE MODE; SELECT 'held',pg_backend_pid()"
    ) as blocker:
        start = time.monotonic()
        with process(src.pair("backup", pair), diagnostics=True) as child:
            while True:
                waiting = src.sql(
                    "postgres",
                    f"""SELECT application_name FROM pg_stat_activity
                    WHERE datname=current_database() AND usename=current_user
                    AND wait_event_type='Lock' AND {blocker}=ANY(pg_blocking_pids(pid))
                    AND application_name LIKE 'omny_pair_%_metadata'""",
                )
                if waiting:
                    break
                require(
                    child.poll() is None and time.monotonic() - start < 15, "metadata did not block"
                )
                time.sleep(0.1)
            require(
                re.fullmatch("omny_pair_[0-9a-f]{16}_metadata", waiting),
                "ambiguous metadata waiter",
            )
            name = waiting.removesuffix("_metadata")
            for db in ("postgres", "postgres-logs"):
                roles = src.sql(
                    db,
                    f"""SELECT application_name FROM pg_stat_activity
                    WHERE starts_with(application_name,'{name}_') AND xact_start IS NOT NULL
                    AND backend_xid IS NOT NULL ORDER BY application_name""",
                )
                expected = sorted(
                    f"{name}_{role}" for role, (service, _) in LOCKS.items() if service == db
                )
                require(roles.splitlines() == expected, "missing original gate transaction")
            if mode == "gate":
                require(src.snapshot() == initial, "changed fixture before gate termination")
                terminate_gate(src, "route", name)
            elif mode == "cancel":
                child.terminate()
            require(child.wait(timeout=25) == 1, "backup unexpectedly completed")
            error = child.stdout.read(512)
            reason = {
                "timeout": "postgres metadata: exit",
                "cancel": "KeyboardInterrupt",
                "gate": "route ",
            }[mode]
            require(
                reason in error and name in error, f"{mode}: unexpected reason for metadata failure"
            )
            require(not (pair / "pair.json").exists(), "published on metadata failure")
        # Never release the blocker to make a leaked backend disappear.
        deadline = time.monotonic() + 2
        for db in ("postgres", "postgres-logs"):
            while (
                src.sql(
                    db,
                    f"SELECT count(*) FROM pg_stat_activity WHERE starts_with(application_name,'{name}_')",
                )
                != "0"
            ):
                require(time.monotonic() < deadline, f"{db}: leaked metadata session")
                time.sleep(0.1)
        require(
            src.sql(
                "postgres",
                f"SELECT count(*) FROM pg_locks WHERE pid={blocker} AND relation='ingest_receipts'::regclass AND mode='AccessExclusiveLock' AND granted",
            )
            == "1",
            "competitor exited early",
        )
        print(
            f"metadata {mode}: sessions gone before rollback in {time.monotonic() - start:.2f}s",
            flush=True,
        )


def check_query_limits(src):
    # Read the settings inside the same psql session as the SELECT.
    query = """SELECT count(*) FROM pg_settings WHERE CASE name
        WHEN 'lock_timeout' THEN setting::int BETWEEN 1 AND 5000
        WHEN 'statement_timeout' THEN setting::int BETWEEN 1 AND 10000
        ELSE false END"""
    with BackupSession(src.compose) as session:
        for db, phase in (
            ("postgres", "schema"),
            ("postgres", "metadata"),
            ("postgres-logs", "metadata"),
        ):
            require(
                session.command(db, phase, query) == b"2\n", f"{db} {phase}: missing server limits"
            )


def exercise(src, initial, folder, invoke, refused):
    check_query_limits(src)
    before = metadata(src)

    def check(pair):
        released(src)
        require(not (pair / "pair.json").exists(), "published after gate failure")
        require(metadata(src) == before, "source metadata changed")
        refused(pair)

    require(src.snapshot() == initial, "changed fixture")
    pair = folder / "missing"
    src.sql("postgres", "UPDATE logs_catalog_version SET singleton=false")
    try:
        invoke(src.pair("backup", pair), "missing singleton", "catalog acquire: barrier not held")
    finally:
        require(src.snapshot() == initial, "changed fixture")
        src.sql("postgres", "UPDATE logs_catalog_version SET singleton=true")
    check(pair)
    pair = folder / "blocked"
    require(src.snapshot() == initial, "changed fixture")
    with conflict(src, "SELECT 'held',pg_backend_pid() FROM logs_route WHERE singleton FOR UPDATE"):
        invoke(src.pair("backup", pair), "lock conflict", "route acquire")
    check(pair)
    for mode in ("timeout", "cancel", "gate"):
        pair = folder / ("metadata-" + mode)
        blocked_metadata(src, initial, mode, pair)
        check(pair)
    for role in LOCKS:
        pair = folder / ("lost-" + role)
        interrupt(src, initial, role, pair)
        check(pair)
