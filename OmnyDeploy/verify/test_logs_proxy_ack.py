"""Deterministic journal and custody checks for the version stand."""
import base64
import json
from pathlib import Path
import tempfile
import threading
import unittest
from unittest.mock import Mock, patch

import logs_proxy_ack as contract


class ProxyAckTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.folder = Path(tmp.name)
        self.journal = self.folder / 'proxy-acks'
        spool = self.folder / 'spool.dat.segments'
        spool.mkdir()
        self.records = []
        self.owners = {}
        for name in ('log-first', 'metric-first', 'concurrent', 'lost'):
            key = 'proxy-' + name
            log_wins = name != 'metric-first'
            self.owners[key] = 'vm_log' if log_wins else 'metric'
            self.records.extend([
                f'IS34 {key} {str(log_wins).lower()} stored \n',
                f'IS34 {key} {str(not log_wins).lower()} rejected sample_id_conflict\n',
            ])
            raw = dict(sample=dict(sample_id=key), log=None if log_wins else dict(sample_id=key))
            entry = dict(Raw=base64.b64encode(json.dumps(raw).encode()).decode(), Reason='sample_id_conflict')
            (spool / (key + '.reject')).write_text(json.dumps(entry))
        self.full = ''.join(self.records)
        self.journal.write_text(self.full)
        self.batches = []
        self.swap = False
        self.concurrent = {}
        self.barrier = threading.Barrier(2, timeout=3)

    def line(self, tcp, request):
        key = request['data'][0]['sample_id']
        batch = request['batch_id']
        self.batches.append(batch)
        if key.startswith('ol1:'):
            return dict(response='failed')
        if self.swap and key == 'proxy-concurrent':
            kind = request['request']
            self.concurrent[kind] = batch
            self.barrier.wait()
            batch = self.concurrent['agent data' if kind == 'log data' else 'log data']
        return dict(batch_id=batch, results=[dict(sample_id=key, status='stored')])

    def check_contract(self, snapshots):
        polls = iter(snapshots)
        status = Mock()

        def read_status():
            queue, text = next(polls, snapshots[-1])
            self.journal.write_text(text)
            return {'queue': queue}

        def poll(check):
            for _ in range(4):
                if result := check():
                    return result
            raise TimeoutError(check.__name__)

        status.side_effect = read_status
        project = Mock()
        project.sql.return_value = '1'
        with patch.object(contract, 'until', poll), patch.object(contract, 'new_sql', return_value='1'), \
                patch.object(contract, 'assert_receipts') as verify, patch('builtins.print'):
            contract.legacy_proxy_contract(project, self.folder, 0, status, self.line,
                                           dict(sample_id='proxy-lost'))
            verify.assert_called_once_with(project, self.owners)
        self.assertEqual(status.call_count, len(snapshots))

    def test_complete(self):
        self.check_contract([(0, self.full)])
        self.assertEqual(len(set(self.batches)), len(self.batches))

    def test_delayed(self):
        self.check_contract([(0, ''.join(self.records[:-1])), (0, self.full)])

    def test_partial(self):
        self.check_contract([(0, self.full[:-6]), (0, self.full[:-1]), (0, self.full)])

    def test_pending_queue(self):
        self.check_contract([(1, self.full), (0, self.full)])

    def test_missing(self):
        with self.assertRaisesRegex(TimeoutError, 'proxy-lost.*metric'):
            self.check_contract([(0, ''.join(self.records[:-1]) + 'IS34 proxy-lost false retry busy\n')])

    def test_double_success(self):
        with self.assertRaisesRegex(RuntimeError, 'proxy-lost terminal ACKs'):
            self.check_contract([(0, ''.join(self.records[:-1]) + 'IS34 proxy-lost false stored \n')])

    def test_contradictory(self):
        with self.assertRaisesRegex(RuntimeError, 'non-idempotent'):
            self.check_contract([(0, self.full + 'IS34 proxy-lost false stored \n')])

    def test_swapped_concurrent_replies(self):
        self.swap = True
        with self.assertRaisesRegex(RuntimeError, 'custody mismatch proxy-concurrent'):
            self.check_contract([(0, self.full)])


if __name__ == '__main__':
    unittest.main()
