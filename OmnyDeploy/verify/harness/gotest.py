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
        result = subprocess.run(
            ["go", "test", *flags, "-count=1", "-v", "-run", selection, package],
            check=False,
            cwd=ROOT / "OmnyLogs",
            env=self.env,
            stdout=subprocess.PIPE,
            text=True,
            timeout=200,
        )
        print(result.stdout, flush=True)
        result.check_returncode()
        for case in cases:
            require(
                result.stdout.count(f"--- PASS: {case} ") == 1,
                f"{package}: expected one pass for {case}",
            )
        require("--- SKIP:" not in result.stdout, f"{package}: skipped test")
        return result.stdout
