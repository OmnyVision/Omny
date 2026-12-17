"""Compatibility acceptance with the existing agent SQLite outbox and proxy spool."""
import contextlib
import copy
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import sqlite3
import ssl
import subprocess
import tempfile
import time
from urllib.request import urlopen

from logs_stage1 import new_sql, port, request
from logs_stage2 import model
from logs_proxy_ack import assert_receipts, legacy_proxy_contract
from stand import Project, ROOT, bootstrap, require, run, until


def free_port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def line(target, body, tls=None):
    with socket.create_connection(('127.0.0.1', target), timeout=5) as raw:
        with (tls.wrap_socket(raw, server_hostname='omny-server') if tls else raw) as conn:
            conn.sendall(json.dumps(body).encode() + b'\n')
            return json.loads(conn.makefile('rb').readline())


@contextlib.contextmanager
def process(folder, name, config):
    file = folder / (name + '.yaml')
    file.write_text(json.dumps(config))
    with contextlib.ExitStack() as stack:
        stdout = None
        if name == 'proxy' and (folder/'observe.json').exists():
            stdout = stack.enter_context((folder/'proxy-acks').open('ab'))
        child = stack.enter_context(subprocess.Popen([folder / ('omny-' + name), '-config', file], stdout=stdout))
        try:
            yield child
        finally:
            if child.poll() is None:
                child.kill()
            child.wait(timeout=10)


@contextlib.contextmanager
def block_log_commit(p, local=False):
    service, user, name = ('postgres','omny','omny') if local else ('postgres-logs','postgres','omny_logs')
    cmd = [*p.command, 'exec', '-T', service, 'psql', '-XqAt',
           '-v', 'ON_ERROR_STOP=1', '-U', user, '-d', name]
    with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as db:
        db.stdin.write('BEGIN; LOCK TABLE vm_logs IN SHARE MODE;\n\\echo locked\n')
        db.stdin.flush()
        require(db.stdout.readline().strip() == 'locked', 'fixture lock')
        try:
            yield
        finally:
            db.stdin.close()
            require(db.wait(timeout=10) == 0, 'release fixture lock')


def wait_for_insert(p):
    until(lambda: new_sql(p, "SELECT count(*) FROM pg_locks WHERE relation='vm_logs'::regclass AND NOT granted") != '0', 40)


def agent_replay(p, folder, direct_address=None, replacement=None):
    fixture = folder / 'source.log'
    fixture.touch()
    cert = folder / 'agent'
    queue = folder / 'outbox'
    config = dict(ServerActive=f'127.0.0.1:{p.port(10051)}', Hostname='stage1-other',
                  HealthListen='127.0.0.1:0', ListenPort=free_port(), QueueDir=str(queue),
                  ActiveFormat='zbxd', TLSConnect='cert', TLSServerName='omny-server',
                  TLSCertFile=str(cert/'tls.crt'), TLSKeyFile=str(cert/'tls.key'), TLSCAFile=str(cert/'ca.crt'),
                  Logs=dict(Enabled=True, Sources=[dict(Name='agent', Path=str(fixture))]))

    if direct_address:
        config['Logs'].update(Address=direct_address, TLS=dict(mode='cert', cert_file=str(cert/'tls.crt'),
            key_file=str(cert/'tls.key'), ca_file=str(cert/'ca.crt'), server_name='omny-logs'))

    def rows(table):
        if not (queue/'agent.db').exists():
            return []
        with contextlib.closing(sqlite3.connect(queue/'agent.db')) as db:
            if not db.execute("SELECT 1 FROM sqlite_master WHERE name=?", (table,)).fetchall():
                return []
            return db.execute('SELECT * FROM '+table).fetchall()

    log_count = lambda: new_sql(p, "SELECT count(*) FROM vm_logs WHERE message='agent-replay'")
    with process(folder, 'agent', config) as child:
        until(lambda: rows('cursor'))
        with block_log_commit(p):
            fixture.write_text('agent-replay\n')
            until(lambda: any(r[2]=='log data' for r in rows('queue')))
            p.sql("UPDATE logs_route SET mode='forward'")
            wait_for_insert(p)
            if replacement:
                # The first send is already in flight. The next record must survive
                # upgrade without ever having reached the receiver.
                with fixture.open('a') as log:
                    log.write('agent-pending\n')
                until(lambda: sum(r[2] == 'log data' for r in rows('queue')) == 2, 8)
            child.send_signal(signal.SIGSTOP)
        until(lambda: log_count() == '1')
    require(any(r[2]=='log data' for r in rows('queue')), 'agent consumed lost ACK')
    pending=sum(len(row[3]) for row in rows('queue') if row[2]=='log data')
    queued = {json.loads(row[3])['message']: row[1] for row in rows('queue') if row[2] == 'log data'}
    if replacement:
        require(set(queued) == {'agent-replay', 'agent-pending'}, 'unexpected outbox before upgrade')
        require(new_sql(p, "SELECT count(*) FROM vm_logs WHERE message='agent-pending'") == '0',
                'pending agent log committed early')
        (replacement / 'omny-agent').replace(folder / 'omny-agent')
    started=time.monotonic()
    with process(folder, 'agent', config):
        until(lambda: not any(r[2]=='log data' for r in rows('queue')))
        if direct_address:
            fixture.rename(fixture.with_suffix('.log.1'))
            fixture.write_text('after-direct-rotation\n')
            until(lambda: new_sql(p,"SELECT count(*) FROM vm_logs WHERE message='after-direct-rotation'") == '1')
            before=int(p.sql('SELECT count(*) FROM history_uint'))
            with block_log_commit(p):
                with fixture.open('a') as log:
                    log.write('waiting-for-log-ack\n')
                until(lambda: any(r[2]=='log data' for r in rows('queue')))
                until(lambda: int(p.sql('SELECT count(*) FROM history_uint')) > before)
            until(lambda: new_sql(p,"SELECT count(*) FROM vm_logs WHERE message='waiting-for-log-ack'") == '1')

    require(log_count() == '1' and not rows('rejected'), 'agent replay duplicated or rejected')
    if direct_address:
        actual = new_sql(p, "SELECT message,sample_id FROM vm_logs WHERE message IN ('agent-replay','agent-pending') ORDER BY 1")
        require(actual.splitlines() == [k+'|'+queued[k] for k in sorted(queued)], 'outbox IDs changed')
        assert_receipts(p, {key: 'vm_log' for key in queued.values()})
    print('Agent outbox replay OK',dict(pending_bytes=pending,drain_seconds=round(time.monotonic()-started,3)),flush=True)


def proxy_replay(p, folder, outage_host_id=None, replacement=None, check_ownership=False):
    tcp, health = free_port(), free_port()
    cert = folder/'proxy'
    cfg = dict(name='stage2-proxy', server=f'127.0.0.1:{p.port(9090)}',
               trapper_listen=f'127.0.0.1:{tcp}', health_listen=f'127.0.0.1:{health}',
               tls=dict(mode='cert', cert_file=str(cert/'tls.crt'), key_file=str(cert/'tls.key'),
                        ca_file=str(cert/'ca.crt'), server_name='omny-server'),
               spool=dict(path=str(folder/'spool.dat'), max_size_mb=16, flush_interval='4s'))

    def status():
        try:
            with urlopen(f'http://127.0.0.1:{health}/status',timeout=2) as res:
                return json.load(res)
        except OSError:
            return {}

    def verify_outage():
        # Seal a log-only segment while Logs is down, then admit a later metric.
        run(*p.command, 'stop', 'omny-logs')
        require(not subprocess.check_output([*p.command, 'ps', '-q', '--status', 'running', 'omny-logs']).strip(),
                'OmnyLogs still running')
        with process(folder, 'proxy', cfg):
            until(lambda: status().get('config_id'))
            log = dict(sample_id='is31-log', clock=int(time.time()), source='is31', message='outage replay')

            def admit(kind, row):
                ack = line(tcp, dict(request=kind, host='stage1-main', batch_id='is31', data=[row]))
                require(ack['results'][0]['status'] == 'stored', str(ack))

            admit('log data', log)
            until(lambda: status().get('send_failures', 0) > 0)
            admit('log data', log)  # Simulate a lost Agent → Proxy ACK.
            admit('agent data', dict(sample_id='is31-metric', clock=int(time.time()),
                                     key='stage1-metric', value='7'))
            until(lambda: p.sql("SELECT count(*) FROM history_uint WHERE sample_id='is31-metric' AND value=7") == '1')
            require(status().get('queue', 0) >= 2, 'queued logs disappeared during the outage')

        p.up('omny-logs')
        with process(folder, 'proxy', cfg):
            until(lambda: status().get('queue') == 0)
            require(status().get('rejected') == 0, 'unexpected rejection after outage replay')
        require(p.sql("SELECT count(*) FROM ingest_receipts WHERE sample_id='is31-metric'") == '1',
                'metric receipt count')
        require(new_sql(p, "SELECT count(*) FROM log_receipts WHERE sample_id='is31-log'") == '1',
                'log receipt count')
        require(new_sql(p, "SELECT count(*) FROM vm_logs WHERE sample_id='is31-log'") == '1',
                'log row count')
        require(new_sql(p, f"SELECT count(*) FROM vm_logs WHERE sample_id='is31-log' AND hostid={int(outage_host_id)} "
                         "AND source='is31' AND message='outage replay'") == '1', 'unexpected log identity')
        print('IS-31 proxy outage OK: later metric committed during outage, one log after restart', flush=True)

    if outage_host_id is not None and not replacement:
        verify_outage()

    with process(folder,'proxy',cfg) as child:
        until(lambda: status().get('config_id'))
        with block_log_commit(p):
            for i in range(4):
                record = dict(sample_id='spool-'+str(i),clock=int(time.time()))
                kind = 'agent data' if i%2 else 'log data'
                record.update(dict(key='stage1-metric',value='7') if i%2 else dict(source='spool',message='spool replay'))
                ack = line(tcp,dict(request=kind,host='stage1-main',batch_id='sender',data=[record]))
                require(ack['results'][0]['status']=='stored', str(ack))
            pending=status()['unconfirmed_bytes']
            wait_for_insert(p)
            if check_ownership:
                lost = dict(sample_id='proxy-lost', clock=int(time.time()), source='test', message='test')
                # Drop the TCP answer and observe the queued item before killing the old process.
                before = status()['queue']
                with socket.create_connection(('127.0.0.1', tcp), timeout=5) as conn:
                    body = dict(request='log data', host='stage1-main', batch_id='lost', data=[lost])
                    conn.sendall(json.dumps(body).encode() + b'\n')
                    until(lambda: status()['queue'] > before, 5)
            child.send_signal(signal.SIGSTOP)
        until(lambda: new_sql(p,"SELECT count(*) FROM vm_logs WHERE source='spool'") == '2')
        require(p.sql("SELECT count(*) FROM history_uint WHERE sample_id LIKE 'spool-%'")=='2','mixed metric commit')
    if replacement:
        require(new_sql(p, "SELECT count(*) FROM log_receipts WHERE sample_id='proxy-lost'") == '0',
                'pending proxy log committed early')
        (replacement / 'omny-proxy').replace(folder / 'omny-proxy')
    started=time.monotonic()
    with process(folder, 'proxy',cfg):
        until(lambda: status().get('last_success',0)>0 and status().get('queue')==0)
        require(status()['rejected']==0,'spool rejected replay')
        expected = {'spool-'+str(i): 'metric' if i%2 else 'vm_log' for i in range(4)}
        if check_ownership:
            expected['proxy-lost'] = 'vm_log'
        assert_receipts(p, expected)
        if check_ownership:
            legacy_proxy_contract(p, folder, tcp, status, line, lost)
    require(new_sql(p,"SELECT count(*) FROM vm_logs WHERE source='spool'")=='2','duplicate logs')
    require(p.sql("SELECT count(*) FROM history_uint WHERE sample_id LIKE 'spool-%'")=='2','duplicate metrics')
    print('Mixed proxy spool replay OK',dict(pending_bytes=pending,drain_seconds=round(time.monotonic()-started,3)),flush=True)
    if outage_host_id is not None and replacement:
        # Exercise the upgraded proxy with an independent spool. Keep the
        # collision journal intact for diagnostics until the stand exits.
        cfg['spool']['path'] = str(folder/'outage.dat')
        verify_outage()


def verify(p,folder):
    p.up('omny-server')
    bootstrap(p,secrets.token_hex(16))
    host,_=p.host_item('stage1-main','stage1-metric',7)
    p.host_item('stage1-other','other-metric',7)
    p.sql(f'UPDATE hosts SET proxyid=77 WHERE hostid={host}')
    p.up('omny-logs','server-secondary')
    tls=ssl.create_default_context(cafile=str(folder/'agent/ca.crt'))
    tls.load_cert_chain(folder/'agent/tls.crt',folder/'agent/tls.key')
    body=dict(request='log data',host='stage1-main',data=[dict(source='legacy',message='local')])
    with ThreadPoolExecutor(max_workers=2) as workers:
        with block_log_commit(p, local=True):
            delivery = workers.submit(line,p.port(10051),body,tls)
            until(lambda:p.sql("SELECT count(*) FROM pg_locks WHERE relation='vm_logs'::regclass AND NOT granted")!='0',8)
            pause = workers.submit(p.sql,"UPDATE logs_route SET mode='paused'")
            until(lambda:p.sql("SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE 'UPDATE logs_route%'")!='0',5)
        require('failed: 0;' in delivery.result()['info'],'accepted local batch lost during drain')
        pause.result()
    run(*p.command,'restart','omny-server')
    p.up('omny-server')
    p.connect()
    require(line(p.port(10051),body,tls)['response']=='failed','pause lost after restart')
    require(p.sql("SELECT count(*) FROM vm_logs WHERE source='legacy'")=='1','local route')
    agent_replay(p,folder)
    proxy_replay(p,folder)
    body['data']=[dict(source='legacy',message=str(i),clock=int(time.time())+i) for i in range(3)]
    require('failed: 0;' in line(p.port(10051),body,tls)['info'],'legacy forward')
    path=f'/api/v1/logs?hostid={host}&source=legacy&limit=1&offset=1'
    old=port(p,'omny-server',8080)
    actual=request(old,path,p.token)
    require(actual==request(port(p,'omny-logs',8080),path,p.token) and actual[0]==200
            and actual[1]['total']==3 and actual[1]['result'][0]['message']=='1','REST pagination')
    require(request(old,path)[0]==401,'REST auth')
    require(request(port(p,'server-secondary',8080),path,p.token)==actual,'second server replica ignored route')

    def check(scenario):
        env=dict(os.environ,STAGE3_SCENARIO=scenario,STAGE2_CERTS=str(folder),
                 STAGE2_SERVER_RPC=f'127.0.0.1:{p.port(9090)}')
        run('go','test','-count=1','-run','^TestMixedAdapter$','./verify',env=env,cwd=ROOT/'OmnyLogs')
    check('size')
    check('malformed')
    require(new_sql(p,"SELECT count(*) FROM log_receipts WHERE sample_id='malformed-log'")=='0','invalid stream committed prefix')
    check('conflict')
    require(p.sql("SELECT count(*) FROM sample_owners WHERE sample_id='conflict-log'")=='0','conflict wrote an ID')
    p.sql("""CREATE FUNCTION fail_metric_fixture() RETURNS trigger LANGUAGE plpgsql AS $$
          BEGIN RAISE EXCEPTION 'fixture metric store unavailable'; END $$;
          CREATE TRIGGER metric_fixture BEFORE INSERT ON ingest_receipts FOR EACH STATEMENT
          EXECUTE FUNCTION fail_metric_fixture()""")
    check('metric-off')
    p.sql('DROP TRIGGER metric_fixture ON ingest_receipts; DROP FUNCTION fail_metric_fixture()')
    run(*p.command,'stop','omny-logs')
    check('logs-off')
    require(request(old,path,p.token)[0]==503,'REST outage')
    require(p.sql("SELECT count(*) FROM vm_logs WHERE source='legacy'")=='1','unexpected local fallback')
    print('Adapter modes, independent ACKs, legacy REST and pagination OK',flush=True)


def main():
    name='omny-logs3-test-'+secrets.token_hex(4)
    with tempfile.TemporaryDirectory() as temp:
        folder=Path(temp)
        for service in ('agent','proxy'):
            run('go','build','-o',folder/('omny-'+service),'./cmd/omny-'+service,
                cwd=ROOT/('Omny'+service.title()))
        config=model(folder,name)
        server=config['services']['omny-server']
        server['image']=os.getenv('STAND_SERVER_IMAGE','omny-server:logs-stage3')
        server['ports'].append('127.0.0.1::10051')
        server['environment'].update(LOGS_FORWARD_RPC='omny-logs:9090',LOGS_FORWARD_HTTP='omny-logs:8080')
        with (folder/'server.yaml').open('a') as f:
            f.write('\nagent_tls:\n  accept:\n    mode: cert\n    cert_file: /etc/omny/tls/tls.crt\n'
                    '    key_file: /etc/omny/tls/tls.key\n    ca_file: /etc/omny/tls/ca.crt\n')
        replica = copy.deepcopy(server)
        replica['ports']=['127.0.0.1::8080']
        replica_config=folder/'api.yaml'
        replica_config.write_text((folder/'server.yaml').read_text()+'\nrole: api\n')
        for volume in replica['volumes']:
            if volume['target']=='/etc/omny/omny-server.yaml':
                volume['source']=str(replica_config)
        config['services']['server-secondary']=replica
        config['services']['omny-logs']['image']=os.getenv('STAND_LOGS_IMAGE','omny-logs:stage3')
        if os.getenv('STAND_LOGS_IMAGE'):
            config['services']['logs-migrate']['image']=os.environ['STAND_LOGS_IMAGE']
        p=Project(name,folder,config)
        try:
            verify(p,folder)
        finally:
            run(*p.command,'down','-v','--remove-orphans')


if __name__=='__main__':
    main()
