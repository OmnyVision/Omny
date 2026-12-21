import contextlib
import hashlib
import json
import os
import signal
import stat
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

from backup import backup_session as sessions
from backup import logs_pair
from verify.tests import backup_peer

PEER = Path(backup_peer.__file__).resolve()


class BackupTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.index = 0
        self.enterContext(patch.object(sessions, "POLL_SECONDS", 0.01))
        self.enterContext(patch.object(sessions, "SQL_SECONDS", 2))
        self.enterContext(patch.object(sessions, "EXIT_SECONDS", 0.5))
        self.enterContext(patch.object(sessions, "PING_SECONDS", 0.25))
        self.addCleanup(signal.alarm, 0)
        self.addCleanup(signal.signal, signal.SIGALRM, signal.getsignal(signal.SIGALRM))
        signal.signal(signal.SIGALRM, self.watchdog)
        signal.alarm(60)

    def watchdog(self, *args):
        self.fail("external backup watchdog")

    def attempt(self, fault):
        self.index += 1
        self.run_dir = self.root / str(self.index)
        self.run_dir.mkdir()
        (self.run_dir / "fault").write_text(fault)
        self.folder = self.run_dir / "pair"
        self.cmd = [sys.executable, "-S", "-u", str(PEER)]
        with contextlib.chdir(self.run_dir):
            logs_pair.backup(self.cmd, self.folder)

    def events(self):
        return (self.run_dir / "events").read_text().splitlines()

    def clean(self):
        for pid in self.run_dir.glob("pid-*"):
            with self.assertRaises(ProcessLookupError):
                os.kill(int(pid.name[4:]), 0)

    def refused(self, fault, reason):
        with self.assertRaisesRegex(RuntimeError, reason) as caught:
            self.attempt(fault)
        self.assertNotIn("PRIVATE_MARKER", str(caught.exception))
        self.assertFalse((self.folder / "pair.json").exists())
        with patch.object(logs_pair, "restore_archives") as write, self.assertRaises(RuntimeError):
            logs_pair.restore([], self.folder)
        write.assert_not_called()
        self.clean()

    def test_second_archive(self):
        for role in backup_peer.ROLES:
            for code in (0, 9):
                with self.subTest(role=role, code=code):
                    with patch.object(sessions, "PING_SECONDS", 10):
                        self.refused(f"{role}.exit.second.{code}", role)
                    self.assertIn(f"exit-{role}-{code}", self.events())
                    self.assertIn("second", self.events())
                    self.assertNotIn("second-done", self.events())

    def test_order_and_compatibility(self):
        for fault in ("ordered", "retired", "slow"):
            self.attempt(fault)
            self.clean()
            events = self.events()
            order = [r + ".acquire" for r in backup_peer.ROLES] + [
                "schema",
                "postgres",
                "first",
                "first-done",
                "postgres-logs",
                "second",
                "second-done",
            ]
            self.assertEqual(sorted(order, key=events.index), order)
            if fault == "slow":
                self.assertGreaterEqual(events.count("route.ping"), 2)
            if fault == "ordered":
                self.assertLess(events.index("second-done"), events.index("all-final"))
                for role in backup_peer.ROLES:
                    self.assertLess(events.index("all-final"), events.index(role + ".release"))
                    self.assertLess(events.index(role + ".release"), events.index(role + ".closed"))
            path = self.folder / "pair.json"
            manifest = json.loads(path.read_text())
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)

            def restored(compose, archives, fault=fault, manifest=manifest):
                for db in logs_pair.DATABASES:
                    data = db.encode() + b"\x00\xff"
                    if fault == "slow" and db == "postgres-logs":
                        data += b"slow" * 10
                    self.assertEqual(archives[db].read(), data)
                    self.assertEqual(manifest["archives"][db], hashlib.sha256(data).hexdigest())
                    self.assertEqual(
                        manifest["state"][db], backup_peer.state(db, fault == "retired")
                    )

            with patch.object(logs_pair, "restore_archives", side_effect=restored) as write:
                logs_pair.restore([], self.folder)
            write.assert_called_once()

    def test_acquisition(self):
        for role in backup_peer.ROLES:
            for fault in ("false", "null", "0", "9"):
                with self.subTest(role=role, fault=fault):
                    self.refused(role + ".acquire." + fault, role + " acquire")
                    self.assertNotIn("first", self.events())

    def test_protocol(self):
        for phase, fault in (
            ("acquire", "closed"),
            ("acquire", "large"),
            ("acquire", "stderr"),
            ("final", "pid"),
            ("final", "xid"),
            ("final", "wrong"),
            ("final", "repeat"),
            ("final", "extra"),
            ("release", "0"),
            ("release", "wrong"),
        ):
            with self.subTest(phase=phase, fault=fault):
                self.refused("route." + phase + "." + fault, "route")
        for fault in ("route.close9", "route.hang", "lose-final"):
            with self.subTest(fault=fault):
                self.refused(fault, "route")

    def test_timeouts(self):
        with patch.object(sessions, "SQL_SECONDS", 0.7):
            for fault, phase in (
                ("route.acquire.partial", "route acquire"),
                ("transfer.acquire.silent", "transfer acquire"),
                ("schema.hold", "postgres schema"),
                ("catalog.release.silent", "catalog release"),
            ):
                with self.subTest(fault=fault):
                    self.refused(fault, phase + ".*timeout")
        with patch.object(sessions, "ARCHIVE_SECONDS", 0.5):
            self.refused("first.hold", "postgres archive: timeout")

    def test_other_windows(self):
        for event in ("transfer.acquire", "schema", "postgres", "first", "postgres-logs"):
            with self.subTest(event=event):
                with patch.object(sessions, "PING_SECONDS", 10):
                    self.refused(f"route.exit.{event}.0", "route")
                self.assertIn("exit-route-0", self.events())
                self.assertIn(event, self.events())

    def test_incomplete_modern_metadata(self):
        for fault in ("retired.null", "epoch.null"):
            with self.subTest(fault=fault):
                self.refused(fault, "metadata: invalid state")

    def test_bad_output(self):
        for step, actions in (
            ("schema", ("bad", "error")),
            ("postgres", ("bad", "missing", "error")),
            ("postgres-logs", ("bad", "missing", "error")),
            ("first", ("error", "empty")),
            ("second", ("error", "empty")),
        ):
            for action in actions:
                with self.subTest(step=step, action=action):
                    self.refused(step + "." + action, "archive|schema|metadata")

    def test_publication(self):
        replace = os.replace

        def paused(src, dst):
            self.clean()
            self.assertFalse(dst.exists())
            with self.assertRaises(RuntimeError):
                logs_pair.restore([], self.folder)
            with self.assertRaises(RuntimeError):
                logs_pair.backup(self.cmd, self.folder)
            self.assertEqual(
                set(json.loads(Path(src).read_text())["archives"]), set(logs_pair.DATABASES)
            )
            replace(src, dst)

        with patch.object(os, "replace", side_effect=paused) as rename:
            self.attempt("normal")
        rename.assert_called_once()
        data = {p: p.read_bytes() for p in self.folder.iterdir()}
        with self.assertRaises(RuntimeError):
            logs_pair.backup([], self.folder)
        self.attempt("normal")
        self.assertEqual(data, {p: p.read_bytes() for p in data})

    def test_io_errors(self):
        for failure in ("archive", "manifest", "directory"):
            sync = os.fsync

            def fail(fd, failure=failure, sync=sync):
                kind = os.fstat(fd)
                if (
                    (failure == "directory" and stat.S_ISDIR(kind.st_mode))
                    or (failure == "manifest" and kind.st_size > 100)
                    or failure == "archive"
                ):
                    raise OSError(28, "PRIVATE_MARKER")
                sync(fd)

            with self.subTest(failure=failure), patch.object(os, "fsync", fail):
                if failure == "directory":
                    with self.assertRaisesRegex(RuntimeError, "durability unknown"):
                        self.attempt("normal")
                    with patch.object(logs_pair, "restore_archives") as write:
                        logs_pair.restore([], self.folder)
                    write.assert_called_once()
                else:
                    self.refused("normal", failure)
            self.assertFalse([f for f in self.folder.iterdir() if f.name.startswith("tmp")])
        with patch.object(os, "replace", side_effect=OSError(28, "PRIVATE_MARKER")):
            self.refused("normal", "manifest")

    def test_cli_signals(self):
        for fault, marker in (("route.acquire.silent", "route.acquire"), ("second.hold", "second")):
            for sig in (signal.SIGINT, signal.SIGTERM):
                with self.subTest(fault=fault, sig=sig):
                    self.run_dir = self.root / (marker + str(sig))
                    self.run_dir.mkdir()
                    (self.run_dir / "fault").write_text(fault)
                    docker = self.run_dir / "docker"
                    docker.write_text(f'#!/bin/sh\nexec "{sys.executable}" -S -u "{PEER}" "$@"\n')
                    docker.chmod(0o700)
                    cmd = [
                        sys.executable,
                        logs_pair.__file__,
                        "backup",
                        "--project",
                        "test",
                        "--compose",
                        "x",
                        "--directory",
                        "pair",
                    ]
                    with subprocess.Popen(
                        cmd,
                        cwd=self.run_dir,
                        start_new_session=True,
                        env={**os.environ, "PATH": str(self.run_dir)},
                        stderr=subprocess.PIPE,
                    ) as parent:
                        try:
                            end = time.monotonic() + 8
                            while not (self.run_dir / marker).exists():
                                self.assertIsNone(parent.poll())
                                self.assertLess(time.monotonic(), end)
                                time.sleep(0.02)
                            parent.send_signal(sig)
                            _, error = parent.communicate(timeout=10)
                        finally:
                            if parent.poll() is None:
                                parent.kill()
                    self.assertNotEqual(parent.returncode, 0)
                    self.assertNotIn(b"Traceback", error)
                    self.assertFalse((self.run_dir / "pair/pair.json").exists())
                    self.clean()

    def test_hash_interruption(self):
        real = hashlib.sha256

        class Interrupt:
            def __init__(self):
                self.digest = real()

            def update(self, block):
                Path("hash").touch()
                end = time.monotonic() + 3
                while not Path("exit-route-0").exists():
                    if time.monotonic() > end:
                        raise AssertionError("gate did not exit")
                    time.sleep(0.01)
                self.digest.update(block)

            def hexdigest(self):
                return self.digest.hexdigest()

        with patch.object(hashlib, "sha256", Interrupt), patch.object(sessions, "PING_SECONDS", 10):
            self.refused("route.exit.hash.0", "route")
        self.assertNotIn("second", self.events())

    def test_partial_manifest_and_invalid_archive(self):
        normal = tempfile.NamedTemporaryFile
        for step in ("write", "flush"):

            def partial(*args, step=step, **kwargs):
                f = normal(*args, **kwargs)
                write = f.write

                def broken(*args):
                    if step == "write":
                        write(args[0][:11])
                    self.assertFalse((self.folder / "pair.json").exists())
                    raise OSError(28, "PRIVATE_MARKER")

                setattr(f, step, broken)
                return f

            with patch.object(tempfile, "NamedTemporaryFile", partial):
                self.refused("normal", "manifest")
            self.assertEqual(
                {p.name for p in self.folder.iterdir()}, {"postgres.tar", "postgres-logs.tar"}
            )
        self.attempt("normal")
        path = self.folder / "pair.json"
        m = json.loads(path.read_text())
        (self.folder / "postgres-logs.tar").write_bytes(b"")
        m["archives"]["postgres-logs"] = hashlib.sha256(b"").hexdigest()
        path.write_text(json.dumps(m))
        with patch.object(logs_pair, "restore_archives") as write, self.assertRaises(RuntimeError):
            logs_pair.restore([], self.folder)
        write.assert_not_called()

    def test_secondary_cleanup_failures(self):
        cleanup = sessions.stop

        def fail(child):
            cleanup(child)
            raise OSError("PRIVATE_MARKER")

        with patch.object(sessions, "stop", fail):
            self.refused("catalog.acquire.false", "catalog acquire.*catalog cleanup.*route cleanup")

    def test_blocked_and_short_writes(self):
        with (
            patch.object(sessions.os, "write", side_effect=BlockingIOError),
            patch.object(sessions, "SQL_SECONDS", 0.5),
        ):
            self.refused("normal", "route acquire: response timeout")
        write = os.write
        with patch.object(sessions.os, "write", side_effect=lambda fd, data: write(fd, data[:20])):
            self.attempt("normal")
        self.clean()
