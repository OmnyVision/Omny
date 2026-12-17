"""Observe validated replies in a disposable test build, never in production."""
import base64
from concurrent.futures import ThreadPoolExecutor
import json
import threading
import time
import uuid

from logs_stage1 import new_sql
from stand import ROOT, require, until


def observe_proxy(folder):
    # Go's overlay keeps the checkout intact and only observes responses after
    # normal validation and persistence. No request, payload or credential is logged.
    source = ROOT / 'OmnyProxy/internal/proxy/proxy.go'
    marker = 'applied, err := p.spool.ApplyResults(part, ack)'
    code = source.read_text()
    require(code.count(marker) == 1, 'proxy response observation point changed')
    instrumented = folder / 'observe.go'
    instrumented.write_text(code.replace(marker, marker + r'''
    if err == nil {
        for _, result := range ack.Results {
            fmt.Printf("IS34 %s %t %s %s\n", result.SampleId, part.IsLogs(), result.Status.String(), result.Reason)
        }
    }'''))
    overlay = folder / 'observe.json'
    overlay.write_text(json.dumps({'Replace': {str(source): str(instrumented)}}))
    return ['-overlay', str(overlay)]


def assert_receipts(p, expected):
    # Only fixture IDs, never interpolate arbitrary input into SQL.
    require(all(key.replace('-', '').isalnum() for key in expected), 'unexpected fixture ID')
    ids = ','.join("'" + key + "'" for key in expected)
    owners = p.sql(f"SELECT sample_id,kind FROM sample_owners WHERE sample_id IN ({ids}) ORDER BY 1")
    require(owners.splitlines() == [key + '|' + expected[key] for key in sorted(expected)], 'wrong owners')
    for kind, table in [('metric', 'ingest_receipts'), ('vm_log', 'log_receipts')]:
        sql = f'SELECT sample_id FROM {table} WHERE sample_id IN ({ids}) ORDER BY 1'
        actual = p.sql(sql) if kind == 'metric' else new_sql(p, sql)
        require(actual.splitlines() == sorted(key for key in expected if expected[key] == kind),
                f'{table} identity mismatch')


def wait_for_terminal_acks(journal, status, cases, reserved):
    # ApplyResults releases the spool lock before the overlay prints the ACK.
    # A drained queue alone cannot establish that the journal is complete.
    terminal = {key: {} for key in cases}
    kinds = {'true': 'vm_log', 'false': 'metric'}

    def terminal_results():
        if status().get('queue') != 0:
            return None
        try:
            data = journal.read_bytes()
        except FileNotFoundError:
            return None
        # Split before decoding so a partial UTF-8 character is safe too.
        complete, _, tail = data.rpartition(b'\n')
        for record in complete.splitlines():
            if not record.startswith(b'IS34 '):
                continue
            _, key, is_log, state, reason = record.decode().split(' ', 4)
            require(key != reserved, 'reserved ID forwarded')
            if key not in cases or state == 'retry':
                continue
            kind = kinds[is_log]
            prior = terminal[key].setdefault(kind, (state, reason))
            require(prior == (state, reason), 'non-idempotent terminal response')
        if not tail and all(len(results) == len(kinds) for results in terminal.values()):
            return terminal
        return None

    try:
        return until(terminal_results)
    except TimeoutError as exc:
        missing = [(key, kind) for key in cases for kind in kinds.values() if kind not in terminal[key]]
        raise TimeoutError(f'proxy ACK journal incomplete, missing pairs {missing}') from exc


def legacy_proxy_contract(p, folder, tcp, status, line, lost):
    """The legacy wire ACK accepts custody. Only a receiver can finalize a type."""
    log, metric = 'log data', 'agent data'
    cases = {'proxy-log-first': [log, metric], 'proxy-metric-first': [metric, log],
             'proxy-concurrent': [log, metric], 'proxy-lost': [log, metric]}
    reserved = 'ol1:' + 'a'*32 + ':' + 'b'*32 + ':' + 'c'*64

    def submit(key, kind, barrier=None):
        fields = dict(source='test', message='test') if kind == log else dict(key='stage1-metric', value='7')
        row = lost if key == 'proxy-lost' and kind == log else dict(sample_id=key, clock=int(time.time()), **fields)
        if barrier:
            barrier.wait(timeout=5)
        batch_id = uuid.uuid4().hex
        ack = line(tcp, dict(request=kind, host='stage1-main', batch_id=batch_id, data=[row]))
        if key == reserved:
            require(ack.get('response') == 'failed' and not ack.get('results'), 'extended ID admitted')
            return 'failed'
        require(ack.get('batch_id') == batch_id and ack.get('results') == [dict(sample_id=key, status='stored')],
                f'legacy custody mismatch {key} {kind}: {ack}')
        return 'stored'

    for kind in (log, metric):
        print('ol1 custody', kind, submit(reserved, kind), flush=True)
    for key, order in cases.items():
        if key == 'proxy-concurrent':
            barrier = threading.Barrier(2)
            with ThreadPoolExecutor(max_workers=2) as pool:
                futures = {kind: pool.submit(submit, key, kind, barrier) for kind in order}
                custody = {kind: job.result() for kind, job in futures.items()}
        else:
            first, second = order
            custody = {first: submit(key, first)}
            # Make the two serial cases exercise opposite storage winners,
            # independent of which segment Proxy flushes first.
            if first == log:
                until(lambda: new_sql(p, f"SELECT count(*) FROM log_receipts WHERE sample_id='{key}'") == '1')
            else:
                until(lambda: p.sql(f"SELECT count(*) FROM ingest_receipts WHERE sample_id='{key}'") == '1')
            custody[second] = submit(key, second)
        print('Legacy spool custody', key, custody, flush=True)

    terminal = wait_for_terminal_acks(folder / 'proxy-acks', status, cases, reserved)

    rejected = {key: [] for key in cases}
    for path in (folder/'spool.dat.segments').glob('*.reject'):
        entry = json.loads(path.read_bytes())
        raw = json.loads(base64.b64decode(entry['Raw'], validate=True))
        key = raw['sample']['sample_id']
        require(key in cases, 'unexpected rejected ID')
        rejected[key].append(('vm_log' if raw.get('log') else 'metric', entry['Reason']))
    expected = {}
    for key, results in terminal.items():
        winners = [k for k, result in results.items() if result == ('stored', '')]
        require(len(winners) == 1, f'{key} terminal ACKs {results}')
        winner = expected[key] = winners[0]
        if key != 'proxy-concurrent':
            require(winner == ('vm_log' if cases[key][0] == log else 'metric'), 'changed committed owner')
        loser = 'metric' if winner == 'vm_log' else 'vm_log'
        require(results.get(loser) == ('rejected', 'sample_id_conflict'), f'{key} missing conflict {results}')
        require(rejected[key] == [(loser, 'sample_id_conflict')], f'{key} rejection journal {rejected[key]}')
        print('Terminal ACKs', key, results, 'rejected spool', rejected[key], flush=True)
    assert_receipts(p, expected)
