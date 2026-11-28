from pathlib import Path
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]
FIELD = "string host = 1;"
RPC = "rpc Read(Row) returns (Row);"
SCHEMA = f"""syntax = "proto3";
package test.v1;
option go_package = "example.org/test/v1";
message Row {{ {FIELD} }}
service Monitor {{ {RPC} }}
"""


class CompatibilityTest(unittest.TestCase):
    def test_contract_changes(self):
        changes = [
            (FIELD, FIELD + " optional string zone = 2;", True),
            (FIELD, "string host = 2;", False),
            (FIELD, "int64 host = 1;", False),
            (FIELD, "string other = 1;", False),
            (FIELD, "repeated string host = 1;", False),
            (FIELD, 'reserved 1; reserved "host";', False),
            (RPC, "rpc Read(stream Row) returns (Row);", False),
            (RPC, "rpc Read(Row) returns (stream Row);", False),
        ]
        with tempfile.TemporaryDirectory() as tmp:
            old = Path(tmp) / "old"
            new = Path(tmp) / "new"
            old.mkdir()
            new.mkdir()
            (old / "test.proto").write_text(SCHEMA)
            for before, after, compatible in changes:
                with self.subTest(change=after):
                    (new / "test.proto").write_text(SCHEMA.replace(before, after))
                    result = subprocess.run(["bash", ROOT / "verify/compare.sh", old, new],
                                            capture_output=True, text=True)
                    self.assertEqual(result.returncode == 0, compatible, result.stdout + result.stderr)


if __name__ == "__main__":
    unittest.main()
