"""Run named OmnyLogs cases and reject empty or partially skipped test selections."""

import subprocess
from dataclasses import dataclass, field

from verify.harness.project import ROOT, require


@dataclass(frozen=True)
class LogsTests:
    env: dict[str, str] = field(repr=False)

    def run(self, package: str, *cases: str, race: bool = True) -> str:
        if not cases:
            raise ValueError("Select at least one Go test")
        flags = ["-race"] if race else ["-timeout", "90s"]
        selection = "^(" + "|".join(cases) + ")$"
        command = ["go", "test", *flags, "-count=1", "-v", "-run", selection, package]
        return self._execute(command, cases)

    def run_binary(self, binary, case: str) -> str:
        return self._execute([binary, "-test.v", f"-test.run=^{case}$"], (case,))

    def _execute(self, command, cases) -> str:
        result = subprocess.run(
            command,
            check=False,
            cwd=ROOT / "OmnyLogs",
            env=self.env,
            stdout=subprocess.PIPE,
            text=True,
            timeout=200,
        )
        package = command[-1]
        print(result.stdout, flush=True)
        result.check_returncode()
        for case in cases:
            require(
                sum(line.startswith(f"--- PASS: {case} ") for line in result.stdout.splitlines())
                == 1,
                f"{package}: expected one pass for {case}",
            )
        require("--- SKIP:" not in result.stdout, f"{package}: skipped test")
        require("--- FAIL:" not in result.stdout, f"{package}: failed test")
        return result.stdout
