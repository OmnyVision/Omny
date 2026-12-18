import subprocess
from pathlib import Path
from unittest import TestCase

FILTER = Path(__file__).parents[1] / "harness" / "autonomy-report.awk"


class AutonomyReportTests(TestCase):
    def test_summary_and_failure_artifact(self):
        summary = [
            f"Catalogue {name} samples=296 unavailable=44 longest=0.406s GET503=44/296"
            for name in ("omny-logs", "logs-secondary")
        ] + [
            "Catalogue GET pairs=296 joint503=10 ratio=3.38% unmatched=0/0",
            "Control restored replicas=2 recovery=1.054s PASS",
        ]
        restart = "Stock Compose offline startup PASS server=off restored=1 GET=200 remaining_ms=52613->39926"
        lines = [*summary, restart, "Probe omny-logs", "Catalogue B samples=42"]
        lines.extend(line + " extra" for line in [*summary, restart])
        for phases in (0, 1):
            with self.subTest(phases=phases):
                result = subprocess.check_output(
                    ["awk", "-v", f"phases={phases}", "-f", FILTER],
                    input="\n".join(lines) + "\n",
                    text=True,
                )
                self.assertEqual(result.splitlines(), summary + ([restart] if phases else []))
