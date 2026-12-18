import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import redirect_stdout
from io import StringIO
from unittest import TestCase

from verify.harness.catalogue_changes import Probe, availability, paired_gets, report_probe


def probe(t, status=503, ready=200):
    return Probe(t, ready, t, status, t)


class CatalogueTests(TestCase):
    def test_intervals(self):
        samples = [probe(0), probe(1, 200, 503), probe(3, 200), probe(4)]
        self.assertEqual(availability(samples, 6), (3, 3))
        self.assertEqual(availability(samples, 9), (3, 5))

    def test_missing_and_no_reuse(self):
        self.assertEqual(
            paired_gets(
                [probe(0), probe(0.2), probe(0.4, 200)], [probe(0.1), probe(0.4), probe(0.8)]
            ),
            (2, 1, 1, 1),
        )

    def test_no_pairs(self):
        self.assertEqual(paired_gets([probe(0)], [probe(0.101)]), (0, 0, 1, 1))
        self.assertEqual(paired_gets([], []), (0, 0, 0, 0))

    def test_unbuffered_output_keeps_replica_rows_intact(self):
        class YieldingStream(StringIO):
            def write(self, text):
                time.sleep(0)
                return super().write(text)

        def emit(i):
            report_probe("Probe", f"replica-{i % 2}", i, 503)

        with redirect_stdout(YieldingStream()) as stream, ThreadPoolExecutor(2) as pool:
            list(pool.map(emit, range(20)))
        self.assertCountEqual(
            stream.getvalue().splitlines(), [f"Probe\treplica-{i % 2}\t{i}\t503" for i in range(20)]
        )
