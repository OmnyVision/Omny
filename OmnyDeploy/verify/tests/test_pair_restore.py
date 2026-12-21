import contextlib
import hashlib
import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from backup import logs_pair
from verify.tests.backup_peer import state

DATA = "/var/lib/postgresql/data"
COMPOSE = ["docker", "compose", "-p", "trial", "-f", "base", "-f", "last"]


def model():
    data = {
        "name": "trial",
        "services": {},
        "networks": {"default": {"name": "trial_default"}},
        "volumes": {},
    }
    for service, key in zip(logs_pair.DATABASES, ("postgres_data", "logs_pgdata"), strict=True):
        data["volumes"][key] = {"name": "trial_" + key}
        data["services"][service] = {
            "image": "postgres:16-alpine",
            "networks": {"default": None},
            "volumes": [
                {"type": "bind", "target": "/docker-entrypoint-initdb.d", "read_only": True},
                {"type": "volume", "target": DATA, "source": key, "volume": {}},
            ],
        }
    data["services"]["app"] = {
        "networks": {"default": None},
        "ports": [{"host_ip": "127.0.0.1", "target": 5432, "protocol": "tcp"}],
    }
    return data


class RestoreTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.folder = Path(directory.name)
        self.model = model()
        self.calls = []
        manifest = {"created": 0, "state": {}, "archives": {}}
        for service in logs_pair.DATABASES:
            (self.folder / (service + ".tar")).write_bytes(b"fixture")
            manifest["state"][service] = state(service, False)
            manifest["archives"][service] = hashlib.sha256(b"fixture").hexdigest()
        (self.folder / "pair.json").write_text(json.dumps(manifest))

    def reject(self, reason):
        def fake(args, **kwargs):
            self.calls.append(args)
            if args == [*COMPOSE, "config", "--format", "json"]:
                return subprocess.CompletedProcess(args, 0, stdout=json.dumps(self.model))
            if args == [*COMPOSE, "ps", "-a", "-q"]:
                return subprocess.CompletedProcess(args, 0, stdout="stopped")
            raise AssertionError(args)

        with patch("subprocess.run", fake), self.assertRaisesRegex(RuntimeError, reason):
            logs_pair.restore(COMPOSE, self.folder)

    def test_stopped(self):
        self.reject("occupied")

    def test_same_volume(self):
        self.model["volumes"]["logs_pgdata"]["name"] = "trial_postgres_data"
        self.reject("volume")

    def test_missing_database(self):
        del self.model["services"]["postgres-logs"]
        self.reject("postgres-logs")

    def test_bad_checksum(self):
        (self.folder / "postgres-logs.tar").write_bytes(b"bad")
        self.reject("checksum mismatch for postgres-logs")
        self.assertFalse(self.calls)

    def check_schema(self, db, data, valid):
        path = self.folder / "pair.json"
        manifest = json.loads(path.read_text())
        manifest["state"][db] = data
        path.write_text(json.dumps(manifest))
        with patch.object(logs_pair, "restore_archives") as write:
            if valid:
                logs_pair.restore(COMPOSE, self.folder)
                write.assert_called_once()
            else:
                with self.assertRaises(RuntimeError):
                    logs_pair.restore(COMPOSE, self.folder)
                write.assert_not_called()

    def test_server_schema_boundaries(self):
        db = "postgres"
        legacy = state(db, False)
        retired = state(db, True)
        for version in (
            34,
            "00034_log_transfer",
            "00035_retire_vm_logs",
            36,
            "00037_log_id_ownership",
            38,
        ):
            with self.subTest(version=version):
                old = version in (34, "00034_log_transfer")
                self.check_schema(db, dict(legacy, schema=version), old)
                self.check_schema(db, dict(retired, schema=version), not old)
        for version in (True, "00037_", "37.0", "00037_bad name"):
            with self.subTest(version=version):
                self.check_schema(db, dict(retired, schema=version), False)
        for version in (35, 36, 37):
            for value in (None, False, 4, "wrong", "missing"):
                with self.subTest(version=version, generation=value):
                    data = dict(retired, schema=version, ownership_generation=value)
                    if value == "missing":
                        del data["ownership_generation"]
                    self.check_schema(db, data, version < 37 and value in (None, "missing"))
            for flag in (None, False, 1, "missing"):
                with self.subTest(version=version, flag=flag):
                    data = dict(retired, schema=version, legacy_logs_retired=flag)
                    if flag == "missing":
                        del data["legacy_logs_retired"]
                    self.check_schema(db, data, False)

    def test_logs_schema_boundaries(self):
        db = "postgres-logs"
        for version in (4, 5, 7):
            for epoch in (None, 0, 4, -1, False, "4", "missing"):
                with self.subTest(version=version, epoch=epoch):
                    data = dict(
                        state(db, False),
                        schema=version,
                        transfer_epoch=epoch,
                        catalogue_revision=99,
                    )
                    if epoch == "missing":
                        del data["transfer_epoch"]
                    valid = (version < 5 and epoch is None) or (type(epoch) is int and epoch >= 0)
                    self.check_schema(db, data, valid)

    def test_invalid_pairs(self):
        manifest = self.folder / "pair.json"
        original = manifest.read_bytes()
        manifest.unlink()
        self.reject("incomplete")
        manifest.write_text("{")
        self.reject("incomplete")
        manifest.write_bytes(original)
        (self.folder / "postgres-logs.tar").unlink()
        self.reject("incomplete")
        self.assertFalse(self.calls)

    def test_incomplete_state_and_hashes(self):
        manifest = self.folder / "pair.json"
        original = manifest.read_bytes()
        manifest.rename(self.folder / ".pending")
        self.reject("incomplete")
        for db in logs_pair.DATABASES:
            for field in ("archives", "state"):
                data = json.loads(original)
                del data[field][db]
                manifest.write_text(json.dumps(data))
                self.reject("incomplete")
            for key, value in (("schema", True), ("log_receipts", -1), ("is_called", 1)):
                data = json.loads(original)
                data["state"][db][key] = value
                manifest.write_text(json.dumps(data))
                self.reject("incomplete")
        self.assertFalse(self.calls)

    def test_rejects_unsafe_models_before_ps(self):
        for key, value, reason in (
            ("network_mode", "host", "network"),
            ("container_name", "taken", "container_name"),
            ("environment", {"PGDATA": "/other"}, "PGDATA"),
            ("volumes_from", ["source"], "PGDATA"),
            ("networks", {"external": None}, "network"),
            (
                "ports",
                [
                    {"host_ip": "::", "published": "8080-8090"},
                    {"host_ip": "127.0.0.1", "published": "8082"},
                ],
                "overlaps",
            ),
            (
                "ports",
                [
                    {"protocol": "udp", "published": "10162"},
                    {"protocol": "udp", "published": "10162"},
                ],
                "overlaps",
            ),
        ):
            with self.subTest(key=key):
                self.model = model()
                self.model["services"]["postgres-logs"][key] = value
                self.reject(reason)
        for options in (
            {"external": True},
            {"driver": "remote"},
            {"driver_opts": {"device": "/shared"}},
        ):
            self.model = model()
            self.model["volumes"]["logs_pgdata"].update(options)
            self.reject("unsafe volumes")
        self.model = model()
        self.model["networks"]["default"]["external"] = True
        self.reject("unsafe networks")

    def test_overlapping_mounts(self):
        for path in (DATA, DATA + "/nested", "/var/lib", "/"):
            self.model = model()
            self.model["services"]["postgres"]["volumes"].append({"type": "bind", "target": path})
            self.reject("mount")
        self.model = model()
        self.model["services"]["postgres"]["volumes"][1]["type"] = "bind"
        self.reject("volume")

    def test_docker_failure_is_not_empty(self):
        for error in (
            subprocess.TimeoutExpired(COMPOSE, 5),
            subprocess.CalledProcessError(1, COMPOSE, stderr="secret-marker"),
        ):
            with (
                patch("subprocess.run", side_effect=error),
                self.assertRaisesRegex(RuntimeError, "Docker command failed") as caught,
            ):
                logs_pair.restore(COMPOSE, self.folder)
            self.assertNotIn("secret-marker", str(caught.exception))
        with (
            patch(
                "subprocess.run",
                return_value=subprocess.CompletedProcess(COMPOSE, 0, stdout="not json"),
            ),
            self.assertRaisesRegex(RuntimeError, "invalid target"),
        ):
            logs_pair.restore(COMPOSE, self.folder)

    def test_guards_before_extract_and_failure_after_first(self):
        from backup import restore_pair
        from backup.restore_plan import plan

        target = plan(self.model)
        for fail in range(4):
            actions = []

            def fake(argv, phase, actions=actions, fail=fail, **kwargs):
                self.calls.append(argv)
                if argv[:2] == ["docker", "run"]:
                    actions.append((argv[-2:], kwargs.get("stdin")))
                    if len(actions) == fail + 1:
                        raise RuntimeError(phase)
                elif argv[:2] not in (["docker", "create"], ["docker", "ps"], ["docker", "volume"]):
                    raise AssertionError(argv)
                return ""

            with (
                patch.object(restore_pair, "render", return_value=target),
                patch.object(
                    restore_pair,
                    "inventory",
                    return_value={db.volume: ("created", "image") for db in target.databases},
                ),
                patch.object(restore_pair, "run", fake),
                self.assertRaisesRegex(RuntimeError, "incomplete target"),
            ):
                logs_pair.restore(COMPOSE, self.folder)
            self.assertEqual(len(actions), fail + 1)
            for index, ((flag, script), archive) in enumerate(actions):
                self.assertEqual(flag, "-ec")
                self.assertTrue(script.startswith(restore_pair.GUARD))
                self.assertEqual("tar -xf" in script, index >= 2)
                self.assertEqual(archive is not None, index >= 2)

    def test_plan_changed(self):
        from backup import restore_pair
        from backup.restore_plan import plan

        a = plan(self.model)
        self.model["services"]["postgres"]["image"] = "other"
        b = plan(self.model)
        with (
            patch.object(restore_pair, "render", side_effect=[a, b]),
            patch.object(restore_pair, "inventory"),
            patch.object(restore_pair, "run", return_value="") as run,
            self.assertRaisesRegex(RuntimeError, "plan changed"),
        ):
            logs_pair.restore(COMPOSE, self.folder)
        self.assertFalse(any("run" in call.args[0] for call in run.call_args_list))

    def test_ownership_change_prevents_extraction(self):
        from backup import restore_pair
        from backup.restore_plan import plan

        target = plan(self.model)
        expected = {db.volume: ("created", "image") for db in target.databases}
        for changed in (RuntimeError("attached volume"), {}):
            with (
                patch.object(restore_pair, "render", return_value=target),
                patch.object(
                    restore_pair, "inventory", side_effect=[expected, expected, expected, changed]
                ),
                patch.object(restore_pair, "run", return_value=""),
                patch.object(restore_pair, "helper") as helper,
                self.assertRaisesRegex(RuntimeError, "attached volume|volume changed"),
            ):
                logs_pair.restore(COMPOSE, self.folder)
            self.assertEqual(helper.call_count, 2)
            self.assertTrue(all(len(call.args) == 2 for call in helper.call_args_list))


class GuardTests(unittest.TestCase):
    def test_real_shell(self):
        from backup.restore_pair import GUARD

        with tempfile.TemporaryDirectory() as name:

            def check(path, search="/bin:/usr/bin"):
                return subprocess.run(
                    ["sh", "-ec", GUARD],
                    check=False,
                    env={"PGDATA": str(path), "PATH": search},
                    capture_output=True,
                ).returncode

            root = Path(name)
            self.assertEqual(check(root), 0)
            self.assertNotEqual(check(root / "missing"), 0)
            self.assertNotEqual(check(""), 0)
            (root / "\n").touch()
            self.assertNotEqual(check(root), 0)
            (root / ".keep").touch()
            self.assertNotEqual(check(root), 0)
            fail = root / "ls"
            fail.write_text("#!/bin/sh\nexit 2\n")
            fail.chmod(0o700)
            self.assertNotEqual(check(root, name + ":/bin:/usr/bin"), 0)
            self.assertTrue((root / ".keep").exists())

    def test_port_protocol_and_ranges(self):
        from backup.restore_plan import binding

        p = binding("0.0.0.0", "10160-10165", "udp")
        self.assertTrue(p.overlaps(binding("127.0.0.1", "10162", "udp")))
        self.assertFalse(p.overlaps(binding("127.0.0.1", "10162", "tcp")))
        self.assertFalse(binding("127.0.0.1", 80, "tcp").overlaps(binding("127.0.0.2", 80, "tcp")))
        with self.assertRaises(ValueError):
            binding("::", "80-1", "tcp")

    def test_cleanup_preserves_cause(self):
        from backup.restore_pair import temporary_container

        with (
            patch("backup.restore_pair.run", side_effect=RuntimeError("unavailable")),
            self.assertRaisesRegex(RuntimeError, "primary.*cleanup failed"),
            temporary_container("lock", "token"),
        ):
            raise RuntimeError("primary")


class InventoryTests(unittest.TestCase):
    def check_inventory(self, container, expected, ports=(), *others):
        from backup.restore_plan import inventory, plan

        fixture = model()
        fixture["services"]["app"]["ports"] = ports

        def fake(argv, **kwargs):
            if argv == [*COMPOSE, "ps", "-a", "-q"]:
                output = ""
            elif argv == ["docker", "ps", "-aq", "--no-trunc"]:
                output = "\n".join(f"cid{i}" for i in range(len(others) + 1))
            elif argv[:3] == ["docker", "container", "inspect"]:
                if container is None:
                    raise subprocess.TimeoutExpired(argv, 10)
                output = "\n".join(map(json.dumps, (container, *others)))
            elif argv[:3] in (["docker", "volume", "ls"], ["docker", "network", "ls"]):
                output = ""
            elif argv[:3] == ["docker", "image", "inspect"]:
                output = f"sha256:test PGDATA={DATA} PG_MAJOR=16"
            else:
                raise AssertionError(argv)
            return subprocess.CompletedProcess(argv, 0, stdout=output)

        outcome = (
            self.assertRaisesRegex(RuntimeError, expected) if expected else contextlib.nullcontext()
        )
        with patch("subprocess.run", fake), outcome:
            result = inventory(COMPOSE, plan(fixture))
            self.assertEqual(set(result), {"trial_postgres_data", "trial_logs_pgdata"})

    def test_routed_and_published_bindings(self):
        routed = {"HostIp": "::", "HostPort": ""}
        for protocol, port in (("tcp", "8080"), ("udp", "10162")):
            published = {"HostIp": "0.0.0.0", "HostPort": port}
            fixed = [{"published": port, "target": 81, "protocol": protocol}]
            for order in ([routed, published], [published, routed]):
                with self.subTest(protocol=protocol, order=order):
                    host = ["/other", "", {"80/" + protocol: order}, [], {}]
                    self.check_inventory(host, None)
                    self.check_inventory(host, f"occupied port.*{port}/{protocol}", fixed)

    def test_routed_does_not_exempt_other_checks(self):
        ports = {"80/tcp": [{"HostIp": "::", "HostPort": ""}]}
        host = ["/other", "", ports, [], {}]
        volume = ["/second", "", {}, [{"Name": "trial_postgres_data"}], {}]
        self.check_inventory(host, "attached volume", (), volume)
        self.check_inventory(["/trial-postgres-1", "", ports, [], {}], "occupied container")
        self.check_inventory(["/other", "trial", ports, [], {}], "occupied container")
        self.check_inventory(["/other", "", ports, [], {"trial_default": {}}], "attached network")
        self.check_inventory(host, "fixed port", [{"published": "8080", "target": 80}])

    def test_invalid_bindings_still_rejected(self):
        for ip, port in (("::1", ""), ("::", "invalid"), ("0.0.0.0", "65536")):
            host = ["/other", "", {"80/tcp": [{"HostIp": ip, "HostPort": port}]}, [], {}]
            with self.subTest(ip=ip, port=port), self.assertRaises(ValueError):
                self.check_inventory(host, None, [{"published": "8080", "target": 80}])

    def test_project_and_automatic_name(self):
        self.check_inventory(["/one-off", "trial", {}, [], {}], "occupied container")
        self.check_inventory(["/trial-postgres-1", "", {}, [], {}], "occupied container")
        self.check_inventory(["/trial_postgres_1", "", {}, [], {}], "occupied container")

    def test_competing_attachments(self):
        self.check_inventory(
            ["/other", "", {}, [{"Name": "trial_logs_pgdata"}], {}], "attached volume"
        )
        self.check_inventory(["/other", "", {}, [], {"trial_default": {}}], "attached network")

    def test_host_bindings(self):
        ports = {
            "123/tcp": [{"HostIp": "127.0.0.1", "HostPort": "8080"}],
            "162/udp": [{"HostIp": "::", "HostPort": "10162"}],
        }
        host = ["/other", "", ports, [], {}]
        self.check_inventory(host, "occupied port.*8080/tcp", [{"published": "8080", "target": 80}])
        self.check_inventory(
            host,
            "occupied port.*10162/udp",
            [{"published": "10162", "protocol": "udp", "target": 163}],
        )
        self.check_inventory(
            host,
            "fixed port.*10162/tcp",
            [{"published": "10162", "protocol": "tcp", "target": 162}],
        )

    def test_unknown_routed_protocol_is_not_ignored(self):
        ports = {"80/unknown": [{"HostIp": "::", "HostPort": ""}]}
        with self.assertRaises(ValueError):
            self.check_inventory(
                ["/other", "", ports, [], {}], None, [{"published": "8080", "target": 80}]
            )

    def test_inspect_timeout(self):
        self.check_inventory(None, "inspect.*TimeoutExpired")
