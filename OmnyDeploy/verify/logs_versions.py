"""Replay v0.2.0 queues on upgrade, and current UUIDs on released receivers."""
import os
import shutil
from pathlib import Path
import subprocess
import tempfile

from logs_stage5 import main as direct
from logs_stage1 import new_sql
from stand import ROOT, Project, require, run


def upgrade_pair(p, folder, config):
    services = config['services']
    run(*p.command, 'stop', 'omny-logs', 'omny-server')
    previous = services['omny-server']['image']
    services['omny-server']['image'] = os.environ['STAND_SERVER_IMAGE']
    services['logs-migrate']['image'] = os.environ['STAND_LOGS_IMAGE']
    p = Project(p.name, folder, config)
    p.up('omny-server')
    require(p.sql("SELECT max(version) FROM schema_migrations") == '00037_log_id_ownership', 'Server upgrade')
    migrations = ROOT/'OmnyLogs/internal/store/migrations'
    sql = ''
    for n in (4, 5):
        sql += next(migrations.glob(f'{n:03}_*.sql')).read_text()
        sql += f'\nINSERT INTO logs_schema_version VALUES ({n});\n'
    run(*p.command, 'exec', '-T', 'postgres-logs', 'psql', '-Xq', '-U', 'logs_migrator',
        '-d', 'omny_logs', '-v', 'ON_ERROR_STOP=1', input=sql, text=True)
    require(new_sql(p, 'SELECT max(version) FROM logs_schema_version') == '5', 'pre-upgrade')
    for service in ('logs-migrate', 'logs-writer-role') * 2:
        run(*p.command, 'run', '--rm', '--no-deps', service)
    require(new_sql(p, 'SELECT max(version) FROM logs_schema_version') == '6', 'upgrade')
    require(new_sql(p, "SELECT count(*) FROM log_receipts WHERE sample_id LIKE 'spool-%'") == '2', 'lost receipts')
    for version, image in [(3, services['omny-logs']['image']), (5, 'omny-logs:is34-base')]:
        services['omny-logs']['image'] = image
        p = Project(p.name, folder, config)
        old = subprocess.run([*p.command, 'run', '--rm', '--no-deps', 'omny-logs'],
                             capture_output=True, text=True, timeout=30)
        require(old.returncode and f'expected schema version {version}, found 6' in old.stderr + old.stdout,
                'incompatible Logs started')
    services['omny-server']['image'] = previous
    p = Project(p.name, folder, config)
    p.up('omny-server')
    require(p.sql("SELECT count(*) FROM pg_constraint WHERE conname IN ('owner_legacy_id','receipt_legacy_id')") == '2',
            'lost database fence')
    p.sql("""DO $$ BEGIN
        INSERT INTO sample_owners VALUES (repeat('x',134),'metric');
        RAISE EXCEPTION 'old writer bypassed fence';
        EXCEPTION WHEN check_violation THEN NULL;
        END $$""")
    print('Release Server running with fence, Logs 3 and 5 refused schema 6', flush=True)


def main():
    os.environ['GOWORK'] = 'off'
    os.environ.setdefault('STAND_SERVER_IMAGE', 'omny-server:is34')
    os.environ.setdefault('STAND_LOGS_IMAGE', 'omny-logs:is34')
    revision = subprocess.check_output(['git', 'rev-parse', 'v0.2.0^{commit}'], cwd=ROOT, text=True).strip()
    require(revision == 'a70bdc3b23f41d1c420e0ea95c989eb831315e53', 'unexpected release')
    with tempfile.TemporaryDirectory() as tmp:
        release = Path(tmp)
        with subprocess.Popen(['git', 'archive', revision, 'OmnyAgent', 'OmnyProxy', 'OmnyLogs',
                               'OmnyServer', 'OmnyPkg', 'OmnyProto'], cwd=ROOT, stdout=subprocess.PIPE) as archive:
            run('tar', '-xf', '-', cwd=release, stdin=archive.stdout)
            require(archive.wait() == 0, 'archive')
        test = Path('OmnyProxy/internal/spool/ownership_test.go')
        shutil.copy(ROOT/test, release/test)
        run('go', 'test', '-v', '-count=1', '-run', '^TestLegacySpoolRollback$', './internal/spool',
            cwd=release/'OmnyProxy')
        base = release/'base'
        base.mkdir()
        with subprocess.Popen(['git', 'archive', 'a3f1009a1334df4a3fa6c74ff79ed0a74f05fc0b',
                               'OmnyLogs', 'OmnyPkg', 'OmnyProto'], cwd=ROOT, stdout=subprocess.PIPE) as archive:
            run('tar', '-xf', '-', cwd=base, stdin=archive.stdout)
            require(archive.wait() == 0, 'base archive')
        run('docker', 'build', '-t', 'omny-logs:is34-base', '-f', 'OmnyLogs/Dockerfile', '.', cwd=base, timeout=600)
        images = []
        for component in ('Server', 'Logs'):
            tag = 'omny-' + component.lower() + ':is34-v020'
            run('docker', 'build', '-t', tag, '-f', 'Omny' + component + '/Dockerfile', '.', cwd=release, timeout=600)
            images.append(tag)
        direct(clients=release, upgrade=True)
        direct(receivers=images, after_replay=upgrade_pair)
        print('TestMixedVersionQueues PASS', flush=True)


if __name__ == '__main__':
    main()
