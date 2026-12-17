"""Two disposable databases. Never use a developer DSN."""
import json
import os
import sys
from pathlib import Path
import secrets
import subprocess
import tempfile

from logs_stage2 import ROOT, ingest_fixture, model, process_crash
from logs_stage1 import new_sql, port
from stand import Project, require, run


sys.path.insert(0, str(ROOT / 'OmnyDeploy/backup'))
from logs_pair import backup, restore


def recovery(p, folder, config, env):
    run(*p.command, 'stop', 'omny-logs', 'logs-secondary', 'omny-server')
    p.sql("UPDATE logs_route SET mode='paused',hold_host_deletes=true,retention_enabled=false")
    new_sql(p, 'UPDATE logs_transfer_gate SET paused=true')
    transfer = folder / 'transfer'
    run('go', 'build', '-o', transfer, './cmd/omny-logs-transfer', cwd=ROOT/'OmnyLogs')
    credentials = dict(env, LOGS_TRANSFER_SOURCE=env['STAGE2_SERVER_DSN'],
                       LOGS_TRANSFER_DESTINATION=env['STAGE2_LOGS_DSN'])
    for mode in ('rollback-verify', 'rollback-apply'):
        outcome = subprocess.run([transfer, mode], env=credentials, capture_output=True, text=True, timeout=30)
        require(outcome.returncode and 'legacy rollback blocked by extended log IDs' in outcome.stderr, mode)
    pair = folder / 'pair'
    backup(p.command, pair)
    state = json.loads((pair/'pair.json').read_text())['state']
    require(state['postgres-logs']['extended_receipts'] == 2, 'missing exclusive receipts')
    name = p.name + '-restore'
    target = Project(name, folder, json.loads(json.dumps(config).replace(p.name, name)))
    try:
        restore(target.command, pair)
        target.up('postgres', 'postgres-logs')
        require(target.sql('SELECT ownership_generation FROM logs_route') ==
                state['postgres']['ownership_generation'], 'generation lost')
        require(target.sql("SELECT kind FROM sample_owners WHERE sample_id='background'") == 'vm_log',
                'lost reservation')
        require(new_sql(target, "SELECT count(*) FROM log_receipts WHERE octet_length(sample_id)>128") == '2',
                'lost extended receipts')
        require(new_sql(target, 'SELECT paused FROM logs_transfer_gate') == 't', 'restored gate')
        require(new_sql(target, 'SELECT count(*) FROM log_claim_scope') == '0', 'restored authority')
        print('Rollback blocked, pair restored with gate closed and ownership intact', flush=True)
    finally:
        run(*target.command, 'down', '-v', '--remove-orphans')


def main():
    name = 'omny-ownership-' + secrets.token_hex(5)
    with tempfile.TemporaryDirectory() as temp:
        folder = Path(temp)
        config = model(folder, name)
        services = config['services']
        for key in ('logs-secondary', 'logs-migrate', 'omny-logs'):
            services[key]['image'] = os.getenv('STAND_LOGS_IMAGE', 'omny-logs:is34')
        services['omny-server']['image'] = os.getenv('STAND_SERVER_IMAGE', 'omny-server:is34')
        p = Project(name, folder, config)
        try:
            env, _, _, _, address = ingest_fixture(p, folder)

            def test(package, *names):
                result = subprocess.run(['go', 'test', '-race', '-count=1', '-v', '-run',
                                         '^(' + '|'.join(names) + ')$', package],
                                        cwd=ROOT/'OmnyLogs', env=env, stdout=subprocess.PIPE,
                                        text=True, timeout=180)
                print(result.stdout, flush=True)
                if 'TestMixedOwnershipBatch' in names:
                    require(result.stdout.count('--- PASS: TestMixedOwnershipBatch/TestConcurrentOwnership ') == 1,
                            'exclusive ID race')
                require(not result.returncode and '--- SKIP:' not in result.stdout and
                        all(result.stdout.count('--- PASS: ' + case + ' ') == 1 for case in names), package)

            test('./verify', 'TestNetworkIngest')
            for after_claim in (False, True):
                process_crash(p, folder, after_claim)
            run(*p.command, 'stop', 'omny-logs', 'logs-secondary')
            test('./internal/ingest', 'TestClaimOnlyOutage', 'TestMixedOwnershipBatch',
                 'TestLegacyResolutionRecovery', 'TestStaleResolution',
                 'TestSynchronousClaimAcrossTransfer', 'TestClaimQueueQuota')
            p.up('omny-logs', 'logs-secondary')
            env.update(STAGE2_TCP=address('omny-logs', 10051), STAGE2_HTTP=port(p, 'omny-logs', 8080),
                       STAGE2_RPC=address('omny-logs', 9090))
            test('./verify', 'TestCommitBeforeLostACK', 'TestAfterRestart')
            recovery(p, folder, config, env)
        finally:
            run(*p.command, 'down', '-v', '--remove-orphans')


if __name__ == '__main__':
    main()
