"""IS-33. Disposable databases and identities only."""
import copy
import os
from pathlib import Path
import secrets
import subprocess
import tempfile

from logs_stage1 import new_sql, port, request
from logs_stage2 import identities, model, ROOT
from stand import Project, bootstrap, require, run, until


def upgrade(p):
    p.up('postgres-logs')
    migrations = ROOT / 'OmnyLogs/internal/store/migrations'
    sql = 'CREATE TABLE logs_schema_version(version integer PRIMARY KEY);\n'
    for n in range(1, 4):
        sql += next(migrations.glob(f'{n:03}_*.sql')).read_text()
        sql += f'\nINSERT INTO logs_schema_version VALUES ({n});\n'
    sql += """INSERT INTO log_hosts VALUES (987654,false,0);
    INSERT INTO vm_logs(hostid,source,clock,message,sample_id) VALUES (987654,'fixture',extract(epoch from now())::bigint,'kept','kept');
    INSERT INTO log_receipts(sample_id,payload_hash,source_address,value_type) VALUES ('kept','x','{}',-1);"""
    origin = p.sql('SELECT installation_id FROM logs_route WHERE singleton')
    sql += f"""INSERT INTO logs_transfer_runs VALUES ('installed','fixture','{origin}');
    UPDATE logs_transfer_gate SET installed_run='installed';
    INSERT INTO logs_transfer_runs VALUES ('other','fixture',gen_random_uuid());"""
    run(*p.command, 'exec', '-T', 'postgres-logs', 'psql', '-Xq', '-U', 'logs_migrator',
        '-d', 'omny_logs', '-v', 'ON_ERROR_STOP=1', input=sql, text=True)
    run(*p.command, 'run', '--rm', '--no-deps', 'logs-writer-role')
    p.up('legacy-logs')
    run(*p.command, 'stop', 'legacy-logs')
    require(new_sql(p, "SELECT count(*) FROM vm_logs WHERE sample_id='kept'") == '1', 'legacy retention')
    for service in ('logs-migrate', 'logs-writer-role') * 2:
        run(*p.command, 'run', '--rm', '--no-deps', service)
    old = subprocess.run([*p.command, 'run', '--rm', '--no-deps', 'legacy-logs'],
                         capture_output=True, text=True, timeout=30)
    require(old.returncode and 'expected schema version 3, found 6' in old.stderr + old.stdout, 'legacy Logs on schema 6')
    require(new_sql(p, """SELECT max(version) FROM logs_schema_version WHERE
        EXISTS(SELECT FROM vm_logs JOIN log_receipts USING(sample_id) WHERE sample_id='kept')
        AND NOT has_table_privilege('logs_reader','log_claims','SELECT')
        AND NOT has_table_privilege('logs_reader','logs_access','SELECT,UPDATE')
        AND NOT has_table_privilege('logs_reader','logs_access_source','SELECT')
        AND NOT has_table_privilege('logs_writer','logs_transfer_runs','SELECT')
        AND NOT has_table_privilege('logs_writer','logs_transfer_gate','SELECT')
        AND NOT has_table_privilege('logs_writer','logs_access','INSERT,DELETE,TRUNCATE')
        AND (SELECT generation=0 FROM logs_access)""") == '6', 'upgrade')
    require(new_sql(p, 'SELECT expected_origin FROM logs_access_source') == origin, 'installed origin')
    for role, query in [('logs_reader', 'SELECT * FROM logs_access'),
                        ('logs_writer', 'DELETE FROM log_claims'),
                        ('logs_writer', 'UPDATE logs_access SET generation=1')]:
        new_sql(p, 'UPDATE logs_transfer_gate SET paused=true')
        result = subprocess.run([*p.command, 'exec', '-T', 'postgres-logs', 'psql', '-X', '-U', role,
                                 '-d', 'omny_logs', '-c', query], capture_output=True, text=True)
        expected = 'permission denied' if role == 'logs_reader' else 'migration in progress'
        require(result.returncode and expected in result.stderr, role)
    new_sql(p, 'UPDATE logs_transfer_gate SET paused=false')
    address = port(p, 'postgres-logs', 5432).split('//')[1]
    dsn = f"postgres://postgres:{os.environ['LOGS_ADMIN_PASSWORD']}@{address}/omny_logs?sslmode=disable"
    tests = subprocess.run(['go', 'test', '-race', '-v', '-count=10', './internal/snapshot'],
                           cwd=ROOT/'OmnyLogs', env=dict(os.environ, SNAPSHOT_FIXTURE_DSN=dsn),
                           stdout=subprocess.PIPE, text=True, timeout=180)
    print(tests.stdout, flush=True)
    for case in ('PublishRaceAndRestore', 'TransferFence', 'TransferWaitsForWriter'):
        require(tests.returncode == 0 and tests.stdout.count('--- PASS: TestAccessSnapshot' + case + ' ') == 10, case)


def check(p, folder, phase):
    address = port(p, 'postgres-logs', 5432).split('//')[1]
    writer = f"postgres://logs_writer:{os.environ['LOGS_WRITER_PASSWORD']}@{address}/omny_logs?sslmode=disable"
    control = p.port(9091 if phase in ('separate', 'reused', 'revoked') else 9090)
    env = dict(os.environ, STAGE2_CERTS=str(folder), SNAPSHOT_PHASE=phase,
               SNAPSHOT_ADDR=f'127.0.0.1:{control}', SNAPSHOT_WRITER=writer)
    result = subprocess.run(['go', 'test', '-race', '-v', '-count=1', '-run', '^TestAccessSnapshotAuthorizationAndParity$',
                 './verify'], cwd=ROOT/'OmnyLogs', env=env, stdout=subprocess.PIPE, text=True, timeout=90)
    print(result.stdout, flush=True)
    require(result.returncode == 0 and '--- PASS: TestAccessSnapshotAuthorizationAndParity' in result.stdout, phase)


def main():
    name = 'omny-snapshot-' + secrets.token_hex(5)
    with tempfile.TemporaryDirectory() as temp:
        folder = Path(temp)
        ids = identities(folder, ('agent-b', 'proxy-q'))
        config = model(folder, name, ids)
        services = config['services']
        for key in ('logs-secondary', 'logs-migrate', 'omny-logs'):
            services[key]['image'] = os.getenv('STAND_LOGS_IMAGE', 'omny-logs:is33')
        services['omny-server']['image'] = os.getenv('STAND_SERVER_IMAGE', 'omny-server:is33')
        services['omny-server']['ports'].append('127.0.0.1::9091')
        services['legacy-logs'] = copy.deepcopy(services['logs-secondary'])
        services['logs-secondary']['ports'] = ['127.0.0.1::8080']
        services['legacy-logs'].update(image='omny-logs:stage4', restart='no', depends_on={})
        path = folder / 'server.yaml'
        source = path.read_text().replace('proxy_bindings:\n', 'proxy_bindings:\n'
            + f'  "{ids["proxy-q"]}": {{id: 88, name: proxy-q}}\n')
        source += f'  "{ids["proxy-q"]}": [stage1-main, stage1-other]\n'
        path.write_text(source)
        current = services['omny-server']['image']
        services['omny-server']['image'] = 'omny-server:logs-stage4'
        p = Project(name, folder, config)
        try:
            p.up('omny-server', 'postgres-logs')
            check(p, folder, 'legacy')
            services['omny-server']['image'] = current
            p = Project(name, folder, config)
            p.up('omny-server')
            upgrade(p)
            bootstrap(p, secrets.token_hex(16))
            host, _ = p.host_item('stage1-main', 'agent.ping', 7)
            other, _ = p.host_item('stage1-other', 'agent.ping', 7)
            p.sql(f'UPDATE hosts SET proxyid=CASE WHEN hostid={host} THEN 77 ELSE 88 END WHERE hostid IN ({host},{other})')
            run(*p.command, 'restart', 'omny-server')
            p.up('omny-server')
            cursor = p.sql('SELECT revision FROM logs_catalog_version')
            p.up('omny-logs', 'logs-secondary')
            until(lambda: new_sql(p, 'SELECT generation>0 FROM logs_access') == 't', timeout=35)
            check(p, folder, 'agent')
            http = port(p, 'omny-logs', 8080)
            replica = port(p, 'logs-secondary', 8080)
            def confirmed():
                leases = [request(url, '/metrics')[1]['ingest']['snapshot'] for url in (http, replica)]
                print('Replica leases', leases, flush=True)
                return all(info['lease']['trusted'] for info in leases)
            until(confirmed, timeout=45)
            control = p.port(9090)
            run(*p.command, 'stop', 'omny-server')
            require(request(http, f'/api/v1/logs?hostid={host}', p.token)[0] == 503, 'offline read')
            address = port(p, 'postgres-logs', 5432).split('//')[1]
            env = dict(os.environ, STAGE2_CERTS=str(folder), SNAPSHOT_OFFLINE=str(control), STAGE2_TCP=port(p, 'omny-logs', 10051).split('//')[1],
                       STAGE2_LOGS_DSN=f"postgres://postgres:{os.environ['LOGS_ADMIN_PASSWORD']}@{address}/omny_logs?sslmode=disable")
            outage = subprocess.run(['go', 'test', '-race', '-count=1', '-v', '-run', '^Test(ControlOutage|SnapshotDoesNotEnableOfflineIO)$', './verify'],
                                    cwd=ROOT/'OmnyLogs', env=env, stdout=subprocess.PIPE, text=True, timeout=90)
            print(outage.stdout)
            require(outage.returncode == 0 and outage.stdout.count('--- PASS: Test') == 2, 'outage')
            require(new_sql(p, "SELECT count(*) FROM vm_logs WHERE sample_id='offline'") == '0', 'offline write')
            first = int(new_sql(p, 'SELECT generation FROM logs_access'))
            replacement = ids['agent-b']
            lines = source.splitlines()
            lines[lines.index('ingest_sources:')+1] = f'  "{replacement}": [stage1-main]'
            path.write_text('\n'.join(lines) + '\nlogs_access_epoch: 2\n')
            p.up('omny-server')
            check(p, folder, 'agent-b')
            require(p.sql('SELECT revision FROM logs_catalog_version') == cursor, 'host changed')
            require(new_sql(p, f'SELECT generation>{first} AND epoch=2 AND revision={cursor} FROM logs_access') == 't', 'revocation')
            print('Server HighWater', cursor, 'Logs generation/epoch/revision', new_sql(p, 'SELECT generation,epoch,revision FROM logs_access'))
            p.sql(f'UPDATE hosts SET proxyid=88 WHERE hostid={host}')
            run(*p.command, 'restart', 'omny-server')
            p.up('omny-server')
            check(p, folder, 'moved')
            require(p.sql('SELECT revision FROM logs_catalog_version') == cursor, 'proxyid altered cursor')
            path.write_text(source)
            run(*p.command, 'restart', 'omny-server')
            p.up('omny-server')
            check(p, folder, 'stale')
            tls = source.split('\ntls:\n', 1)[1].split('logs_control_fingerprint:')[0]
            path.write_text(source + '\nlogs_access_epoch: 3\nlogs_control_listen: ":9091"\nlogs_tls:\n' + tls)
            run(*p.command, 'restart', 'omny-server')
            p.up('omny-server')
            check(p, folder, 'separate')
            p.sql(f"DELETE FROM hosts WHERE hostid={host}; INSERT INTO hosts(name) VALUES('stage1-main')")
            check(p, folder, 'reused')
            revoked = path.read_text().replace('logs_access_epoch: 3', 'logs_access_epoch: 4')
            path.write_text('\n'.join(line for line in revoked.splitlines() if ids['proxy'] not in line) + '\n')
            run(*p.command, 'restart', 'omny-server')
            p.up('omny-server')
            check(p, folder, 'revoked')
        finally:
            run(*p.command, 'down', '-v', '--remove-orphans')


if __name__ == '__main__':
    main()
