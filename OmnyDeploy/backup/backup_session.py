"""Supervise the three transaction owners and at most one Compose command."""

import contextlib
import os
import secrets
import select
import signal
import subprocess
import time
from dataclasses import dataclass

SQL_SECONDS = 20
PING_SECONDS = 3
ARCHIVE_SECONDS = 6 * 3600
EXIT_SECONDS = 5
POLL_SECONDS = 0.1
LINE_LIMIT = 256
META_LIMIT = 65536

PSQL = 'psql -XqAt -w -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "$POSTGRES_DB"'


def cancellable(command, signal_name):
    # Docker exec can outlive the local CLI. EOF on stdin cancels only this child.
    return f"""
exec 3<&0
{command} </dev/null 3<&- &
worker=$!
( read -r cancel <&3 || :
  kill -{signal_name} "$worker" 2>/dev/null || :
) >/dev/null &
watcher=$!
status=0
wait "$worker" || status=$?
kill "$watcher" 2>/dev/null || :
wait "$watcher" || :
exit "$status"
"""


BASEBACKUP = cancellable(
    'pg_basebackup -w -U "${POSTGRES_USER:-postgres}" -Ft -D - -X fetch --checkpoint=fast', "TERM"
)
# SIGINT asks psql to cancel the running SQL through libpq.
READ_QUERY = cancellable(PSQL + ' -c "$1" -c "$2"', "INT")

# pg_settings exposes these units in milliseconds. Cap, never extend, an existing limit.
IDLE_LIMIT = """
DO $$ BEGIN
 IF (SELECT setting::int NOT BETWEEN 1 AND 60000 FROM pg_settings
     WHERE name='idle_in_transaction_session_timeout') THEN
   SET idle_in_transaction_session_timeout='60s';
 END IF;
END $$;
"""


def query_limits(*, local):
    scope = "LOCAL " if local else ""
    return f"""
DO $$ BEGIN
 IF (SELECT setting::int NOT BETWEEN 1 AND 5000 FROM pg_settings WHERE name='lock_timeout') THEN
   SET {scope}lock_timeout='5s';
 END IF;
 IF (SELECT setting::int NOT BETWEEN 1 AND 10000 FROM pg_settings WHERE name='statement_timeout') THEN
   SET {scope}statement_timeout='10s';
 END IF;
END $$;
"""


QUERY_LIMITS = query_limits(local=False)
BEGIN = IDLE_LIMIT + "BEGIN;" + query_limits(local=True)


@dataclass
class Gate:
    role: str
    child: subprocess.Popen
    identity: tuple | None = None
    phase: str = ""
    marker: bytes = b""
    outgoing: bytes = b""
    incoming: bytes = b""
    deadline: float = 0
    next_ping: float = 0

    def request(self, phase, lock=None):
        self.phase = phase
        token = f"{self.role}_{phase}_{secrets.token_hex(16)}"
        self.marker = token.encode()
        query = f"SELECT '{token}', pg_backend_pid()"
        if phase == "release":
            query = "ROLLBACK; " + query
        else:
            query += ", pg_current_xact_id()::text"
            if lock:
                query = (
                    f"{BEGIN} WITH locked AS MATERIALIZED ({lock} FOR SHARE) "
                    + query
                    + ", COALESCE((SELECT ok FROM locked), false)"
                )
        self.outgoing = (" ".join(query.split()) + ";\n").encode()
        self.deadline = time.monotonic() + SQL_SECONDS

    def fail(self, cause):
        raise RuntimeError(f"{self.role} {self.phase}: {cause}")

    def receive(self):
        try:
            data = os.read(self.child.stdout.fileno(), LINE_LIMIT + 1)
        except BlockingIOError:
            return
        if not data:
            self.fail("unexpected EOF")
        if time.monotonic() >= self.deadline:
            self.fail("response timeout")
        self.incoming += data
        if not self.marker or self.outgoing or len(self.incoming) > LINE_LIMIT:
            self.fail("unexpected output")
        if b"\n" not in self.incoming:
            return
        fields = self.incoming.removesuffix(b"\n").split(b"|")
        if not self.incoming.endswith(b"\n") or fields[0] != self.marker:
            self.fail("invalid challenge")
        if self.phase == "acquire":
            if len(fields) != 4 or fields.pop() != b"t":
                self.fail("barrier not held")
            if not all(x.isdigit() and int(x) > 0 for x in fields[1:]):
                self.fail("invalid backend identity")
            self.identity = tuple(fields[1:])
        expected = self.identity[:1] if self.phase == "release" else self.identity
        if tuple(fields[1:]) != expected:
            self.fail("backend or transaction changed")
        self.incoming = self.marker = b""
        self.next_ping = time.monotonic() + PING_SECONDS

    def send(self):
        try:
            n = os.write(self.child.stdin.fileno(), self.outgoing)
            self.outgoing = self.outgoing[n:]
        except BlockingIOError:
            return
        except BrokenPipeError:
            self.fail("closed input")


def stop(child):
    close_error = None
    for channel in (child.stdin, child.stdout):
        if channel:
            try:
                channel.close()
            except OSError as error:
                close_error = error
    for sig in (None, signal.SIGTERM, signal.SIGKILL):
        if sig is not None and child.poll() is None:
            with contextlib.suppress(ProcessLookupError):
                os.killpg(child.pid, sig)
        try:
            child.wait(timeout=2 if sig else 0.5)
            if close_error:
                raise close_error
            return
        except subprocess.TimeoutExpired:
            pass
    raise RuntimeError("child did not exit")


class BackupSession:
    def __init__(self, compose):
        self.compose = compose
        self.name = "omny_pair_" + secrets.token_hex(8)
        self.gates = []
        self.children = []
        self.finishing = False

    def __enter__(self):
        return self

    def __exit__(self, kind, error, tb):
        errors = []
        for label, child in reversed(self.children):
            try:
                stop(child)
            except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
                errors.append(f"{label} cleanup: {type(exc).__name__}")
        if error is not None and not isinstance(
            error, (KeyboardInterrupt, OSError, RuntimeError, ValueError)
        ):
            for message in errors:
                error.add_note(message)
            return
        if error or errors:
            reason = str(error) if isinstance(error, RuntimeError) else type(error).__name__
            if error is None:
                reason = "cleanup failed"
            detail = "; ".join([reason, *errors])
            raise RuntimeError(
                f"{detail}; verify server cleanup for {self.name} before retry in a new directory"
            ) from None

    def start(self, service, label, command, *args, stdout=subprocess.PIPE, interactive=False):
        script = f"export PGCONNECT_TIMEOUT=8 PGAPPNAME={self.name}_{label}; " + command
        try:
            child = subprocess.Popen(
                [*self.compose, "exec", "-T", service, "sh", "-ec", script, *args],
                stdin=subprocess.PIPE if interactive else subprocess.DEVNULL,
                stdout=stdout,
                stderr=subprocess.DEVNULL,
                bufsize=0,
                start_new_session=True,
            )
        except OSError as error:
            raise RuntimeError(f"{service} {label}: launch failed ({error.errno})") from None
        self.children.append((label, child))
        for stream in (child.stdin, child.stdout):
            if stream:
                os.set_blocking(stream.fileno(), False)
        return child

    def pump(self, timeout=None, output=None):
        if timeout is None:
            timeout = POLL_SECONDS
        reads, writes = {}, {}
        now = time.monotonic()
        for gate in self.gates:
            status = gate.child.poll()
            if status is not None:
                gate.fail(f"premature exit {status}")
            if gate.marker and now >= gate.deadline:
                gate.fail("response timeout")
            if not gate.marker and not self.finishing and now >= gate.next_ping:
                gate.request("ping")
            reads[gate.child.stdout] = gate
            if gate.outgoing:
                writes[gate.child.stdin] = gate
        if output:
            reads[output] = None
        ready, writable, _ = select.select(list(reads), list(writes), [], timeout)
        for fd in ready:
            if reads[fd]:
                reads[fd].receive()
        for fd in writable:
            writes[fd].send()
        return output in ready

    def await_answers(self):
        while any(g.marker for g in self.gates):
            self.pump()
        self.pump(0)

    def acquire(self, role, service, lock):
        gate = Gate(role, self.start(service, role, "exec " + PSQL, interactive=True))
        self.gates.append(gate)
        gate.request("acquire", lock)
        self.await_answers()

    def command(self, service, phase, query=None, archive=None):
        self.pump(0)
        limit = ARCHIVE_SECONDS if archive else SQL_SECONDS
        deadline = time.monotonic() + limit
        if archive:
            child = self.start(service, phase, BASEBACKUP, stdout=archive, interactive=True)
        else:
            child = self.start(
                service, phase, READ_QUERY, "psql", QUERY_LIMITS, query, interactive=True
            )
        output = child.stdout
        data = bytearray()
        while output or child.poll() is None:
            if time.monotonic() >= deadline:
                raise RuntimeError(f"{service} {phase}: timeout")
            if self.pump(output=output):
                try:
                    block = os.read(output.fileno(), META_LIMIT + 1)
                except BlockingIOError:
                    continue
                if not block:
                    output.close()
                    output = None
                data.extend(block)
                if len(data) > META_LIMIT:
                    raise RuntimeError(f"{service} {phase}: excessive output")
        if child.stdin:
            child.stdin.close()
        if child.returncode:
            raise RuntimeError(f"{service} {phase}: exit {child.returncode}")
        self.pump(0)
        return bytes(data)

    def finish(self):
        self.finishing = True
        self.await_answers()
        for phase in ("final", "release"):
            for gate in self.gates:
                gate.request(phase)
            self.await_answers()
        for gate in self.gates:
            if gate.child.poll() is not None:
                gate.fail("premature exit")
            gate.child.stdin.close()
        deadline = time.monotonic() + EXIT_SECONDS
        for gate in self.gates:
            child = gate.child
            try:
                status = child.wait(timeout=max(0, deadline - time.monotonic()))
            except subprocess.TimeoutExpired:
                gate.fail("exit timeout")
            if status or child.stdout.read(1) != b"":
                gate.fail(f"invalid completion (status {status})")
