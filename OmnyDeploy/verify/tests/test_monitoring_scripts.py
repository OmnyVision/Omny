"""Exercise both monitoring scripts against an isolated HTTP API."""

import json
import os
import subprocess
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

from verify.harness.project import DEPLOY

SCRIPTS = DEPLOY / "scripts"
PASSWORD = 'example "quoted" \\ и пробел'


class API(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        data = json.loads(body) if body else {}
        self.server.calls.append((self.path, self.headers.get("Authorization"), data))
        result = {}
        if self.path.endswith("/auth/login"):
            result = {"token": "test-token"}
        elif "/hosts?q=" in self.path:
            result = [{"name": "agent-01", "hostid": 10}]
        elif self.path.endswith("/lld/rules"):
            result = [{"hostid": 10, "name": "Filesystems", "lld_ruleid": 12}]
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"result": result}).encode())

    do_POST = do_GET


class MonitoringServer(HTTPServer):
    def __init__(self):
        super().__init__(("127.0.0.1", 0), API)
        self.calls = []
        self.thread = threading.Thread(target=self.serve_forever, daemon=True)

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *args):
        self.shutdown()
        self.thread.join()
        super().__exit__(*args)


class MonitoringScripts(unittest.TestCase):
    scripts = ("provision_vms.sh", "setup_lld.sh")

    def setUp(self):
        self.server = self.enterContext(MonitoringServer())

    def invoke(self, script, hosts, password=PASSWORD):
        env = dict(
            os.environ,
            BASE=f"http://127.0.0.1:{self.server.server_port}",
            USERNAME="operator",
            PASSWORD=password,
            NO_PROXY="127.0.0.1",
            no_proxy="127.0.0.1",
        )
        return subprocess.run(
            ["bash", SCRIPTS / script, *hosts],
            check=False,
            env=env,
            capture_output=True,
            text=True,
            timeout=10,
        )

    def test_invalid_input_never_reaches_api(self):
        for script in self.scripts:
            for hosts, password in [
                ([], PASSWORD),
                (["agent-01"], ""),
                (["agent-01", "bad'name"], PASSWORD),
            ]:
                with self.subTest(script=script, hosts=hosts, missing_password=not password):
                    self.server.calls.clear()
                    self.assertNotEqual(self.invoke(script, hosts, password).returncode, 0)
                    self.assertFalse(self.server.calls)

    def test_credentials_and_hosts(self):
        for script in self.scripts:
            with self.subTest(script=script):
                self.server.calls.clear()
                proc = self.invoke(script, ["agent-01"])
                proc.check_returncode()
                self.assertNotIn(PASSWORD, proc.stdout + proc.stderr)
                self.assertNotIn("test-token", proc.stdout + proc.stderr)
                self.assertEqual(
                    self.server.calls[0],
                    ("/api/v1/auth/login", None, {"username": "operator", "password": PASSWORD}),
                )
                self.assertEqual(self.server.calls[1][0], "/api/v1/hosts?q=agent-01")
                self.assertGreater(len(self.server.calls), 2)
                for _, auth, _ in self.server.calls[1:]:
                    self.assertEqual(auth, "Bearer test-token")


if __name__ == "__main__":
    unittest.main()
