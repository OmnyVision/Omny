"""Exercise both monitoring scripts against an isolated HTTP API."""

import json
import os
from pathlib import Path
import subprocess
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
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


class MonitoringScripts(unittest.TestCase):
    def test_credentials_and_hosts(self):
        with HTTPServer(("127.0.0.1", 0), API) as server:
            server.calls = []
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                env = dict(os.environ, BASE=f"http://127.0.0.1:{server.server_port}",
                           USERNAME="operator", NO_PROXY="127.0.0.1", no_proxy="127.0.0.1")
                for script in ("provision_vms.sh", "setup_lld.sh"):
                    with self.subTest(script=script):
                        server.calls.clear()
                        cmd = ["bash", str(SCRIPTS / script)]
                        for hosts, password in [([], PASSWORD), (["agent-01"], ""),
                                                (["agent-01", "bad'name"], PASSWORD)]:
                            proc = subprocess.run(cmd + hosts, env=dict(env, PASSWORD=password),
                                                  capture_output=True, timeout=10)
                            self.assertNotEqual(proc.returncode, 0)
                        self.assertFalse(server.calls)
                        proc = subprocess.run(cmd + ["agent-01"], env=dict(env, PASSWORD=PASSWORD),
                                              capture_output=True, text=True, timeout=10, check=True)
                        self.assertNotIn(PASSWORD, proc.stdout + proc.stderr)
                        self.assertNotIn("test-token", proc.stdout + proc.stderr)
                        self.assertEqual(server.calls[0], ("/api/v1/auth/login", None,
                                         {"username": "operator", "password": PASSWORD}))
                        self.assertEqual(server.calls[1][0], "/api/v1/hosts?q=agent-01")
                        self.assertGreater(len(server.calls), 2)
                        for _, auth, _ in server.calls[1:]:
                            self.assertEqual(auth, "Bearer test-token")
            finally:
                server.shutdown()
                thread.join()


if __name__ == "__main__":
    unittest.main()
