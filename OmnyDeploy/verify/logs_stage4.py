"""Rehearse the transfer against disposable TimescaleDB and PostgreSQL volumes."""
import contextlib
import sys
import json
import os
from pathlib import Path
import secrets
import subprocess
import ssl
import tempfile
import time

from logs_stage1 import new_sql, port, request
from logs_stage3 import line
from logs_stage2 import model
from stand import Project, ROOT, bootstrap, require, run

sys.path.insert(0,str(ROOT/"OmnyDeploy/backup"))
from logs_pair import backup, restore


def rehearse(p, folder, config):
    p.up('omny-server', 'postgres-logs')
    for job in ('logs-migrate','logs-writer-role'):
        run(*p.command,'run','--rm','--no-deps','-T',job)
    password=secrets.token_hex(16)
    bootstrap(p,password)
    host, _ = p.host_item('stage1-main', 'stage1-metric', 7)
    cmd = folder/'transfer'
    run('go', 'build', '-o', cmd, './cmd/omny-logs-transfer', cwd=ROOT/'OmnyLogs')
    env = dict(os.environ)
    for service, variable, user, password_var, db in [
        ('postgres','SOURCE','omny','POSTGRES_PASSWORD','omny'),
        ('postgres-logs','DESTINATION','postgres','LOGS_ADMIN_PASSWORD','omny_logs')]:
        addr = port(p,service,5432).split('//')[1]
        env['LOGS_TRANSFER_'+variable] = f'postgres://{user}:{env[password_var]}@{addr}/{db}?sslmode=disable'

    def tool(*args, expected=0):
        r=subprocess.run([cmd,*args],env=env,capture_output=True,text=True,timeout=60)
        require(r.returncode==expected, f'{args[0]} returned {r.returncode}: {r.stderr}')
        if expected: print(r.stderr.strip(),flush=True)
        return r.stdout

    @contextlib.contextmanager
    def snapshot():
        with subprocess.Popen([cmd,'snapshot'],env=env,stdout=subprocess.PIPE,text=True) as proc:
            try:
                token=proc.stdout.readline().strip()
                require(token,'empty snapshot token')
                yield token
            finally:
                proc.terminate()

    def hold():
        p.sql("UPDATE logs_route SET mode='paused',hold_host_deletes=true,retention_enabled=false")
        new_sql(p,"UPDATE logs_transfer_gate SET paused=true,retention_enabled=false")
    hold()
    p.sql("""DO $$ BEGIN BEGIN DELETE FROM hosts WHERE false;
        RAISE EXCEPTION 'missing host deletion barrier'; EXCEPTION WHEN SQLSTATE '55000' THEN NULL; END; END $$""")
    new_sql(p,"""SET ROLE logs_writer; DO $$ BEGIN BEGIN DELETE FROM vm_logs WHERE false;
        RAISE EXCEPTION 'missing destination barrier'; EXCEPTION WHEN SQLSTATE '55000' THEN NULL; END; END $$""")
    with snapshot() as token:
        tool('copy','-snapshot',token,'-run-id','empty')
        tool('verify','-snapshot',token,'-run-id','empty')
        require(new_sql(p,'SELECT is_called FROM vm_logs_logid_seq')=='f','empty sequence advanced')
    p.sql("UPDATE logs_route SET mode='local',hold_host_deletes=false,retention_enabled=true")
    tls=ssl.create_default_context(cafile=str(folder/'agent/ca.crt'))
    tls.load_cert_chain(folder/'agent/tls.crt',folder/'agent/tls.key')
    def send(kind,row):
        payload=dict(request=kind,host='stage1-main',batch_id=row['sample_id'],data=[row])
        ack=line(p.port(10051),payload,tls)
        require(ack['results']==[{'sample_id':row['sample_id'],'status':'stored'}],str(ack))
    replay=dict(sample_id='row-1000',source='omny-load',clock=int(time.time()),message='migrated real ID')
    p.sql(f"""INSERT INTO ingest_receipts(sample_id,payload_hash,source_address,value_type)
        SELECT 'row-'||i,decode(md5(i::text),'hex'),jsonb_build_object('HostID',{host}),-1 FROM generate_series(1,1001)i WHERE i<>1000;
        INSERT INTO vm_logs(hostid,source,clock,message,sample_id)
        SELECT {host},'omny-load',extract(epoch FROM now())::bigint,'quote '' and newline'||chr(10)||i,'row-'||i FROM generate_series(1,999)i""")
    send('log data',replay)
    p.sql(f"""
        INSERT INTO vm_logs(hostid,source,clock,message) VALUES ({host},'legacy',20,'без ID');
        SELECT setval('vm_logs_logid_seq',1100,true)""")
    # Emulate rollback before the first forwarded write.
    hold()
    p.sql("UPDATE logs_route SET mode='local',hold_host_deletes=false,retention_enabled=true")
    require(p.sql("SELECT count(*) FROM vm_logs")=='1001','rollback before cutover')
    hold()
    send('agent data',dict(sample_id='metric-during-pause',clock=int(time.time()),key='stage1-metric',value='4'))
    start=time.monotonic()
    with snapshot() as token:
        args=['-snapshot',token,'-run-id','fixture','-page-size','200']
        stats=json.loads(tool('inventory','-snapshot',token))
        require(stats['Logs']==1001 and stats['ReceiptsWithoutPayload']==1 and stats['Anonymous']==1,'inventory')
        new_sql(p,"""CREATE FUNCTION fail_import() RETURNS trigger LANGUAGE plpgsql AS $$
          BEGIN IF NEW.logid>400 THEN RAISE EXCEPTION 'fixture failure'; END IF; RETURN NEW; END $$;
          CREATE TRIGGER fail_import BEFORE INSERT ON vm_logs FOR EACH ROW EXECUTE FUNCTION fail_import()""")
        tool('copy',*args,expected=1)
        tool('rollback-verify',expected=1)
        require(new_sql(p,'SELECT count(*) FROM vm_logs')=='400','checkpoint not durable')
        new_sql(p,'DROP TRIGGER fail_import ON vm_logs; DROP FUNCTION fail_import()')
        with snapshot() as other:
            tool('copy','-snapshot',other,'-run-id','fixture',expected=1)
        copy_start=time.monotonic()
        tool('copy',*args)
        copy_seconds=time.monotonic()-copy_start
        verify_start=time.monotonic()
        tool('verify',*args)
        verify_seconds=time.monotonic()-verify_start
        new_sql(p,"UPDATE vm_logs SET message='wrong' WHERE logid=1")
        tool('verify',*args,expected=1)
        new_sql(p,"UPDATE vm_logs SET message='quote '' and newline'||chr(10)||1 WHERE logid=1")
        tool('verify',*args)
    elapsed=time.monotonic()-start
    require(new_sql(p,"SELECT last_value FROM vm_logs_logid_seq")=='1100','sequence source watermark')
    p.up('omny-logs')
    path=f'/api/v1/logs?hostid={host}&source=omny-load&limit=20&offset=800'
    old_page=request(port(p,'omny-server',8080),path,p.token)
    require(old_page[0]==200 and old_page==request(port(p,'omny-logs',8080),path,p.token),'migrated API differs')
    new_sql(p,"UPDATE logs_transfer_gate SET paused=false")
    p.sql("UPDATE logs_route SET mode='forward'")
    send('log data',replay)
    require(new_sql(p,"SELECT count(*) FROM vm_logs WHERE sample_id='row-1000'")=='1','migrated ID duplicated')
    send('log data',dict(sample_id='new-after-copy',source='control',clock=int(time.time()),message='после переноса'))
    require(new_sql(p,"SELECT logid FROM vm_logs WHERE sample_id='new-after-copy'")=='1101','first post-copy insert')
    require(p.sql("SELECT count(*) FROM vm_logs WHERE sample_id='new-after-copy'")=='0','unexpected legacy write')
    new_sql(p,"DELETE FROM vm_logs WHERE sample_id='row-1'")
    hold()
    run(*p.command,'stop','omny-logs')
    origin=p.sql("SELECT installation_id FROM logs_route WHERE singleton")
    new_sql(p,"UPDATE logs_transfer_runs SET origin=gen_random_uuid() WHERE run_id='fixture'")
    tool('rollback-verify',expected=1)
    new_sql(p,f"UPDATE logs_transfer_runs SET origin='{origin}' WHERE run_id='fixture'")
    rollback_start=time.monotonic()
    tool('rollback-verify')
    require(p.sql("SELECT count(*) FROM vm_logs WHERE sample_id='row-1'")=='1','dry run modified original')
    tool('rollback-apply')
    require(p.sql("SELECT count(*) FROM vm_logs WHERE sample_id='row-1'")=='0','expired payload revived')
    require(p.sql("SELECT count(*) FROM ingest_receipts WHERE sample_id='row-1'")=='1','expired receipt lost')
    require(p.sql("SELECT message FROM vm_logs WHERE logid=1101")=='после переноса','new log missing after rollback')
    rollback_seconds=time.monotonic()-rollback_start
    backup_start=time.monotonic()
    pair=folder/'pair'
    backup(p.command,pair)
    backup_seconds=time.monotonic()-backup_start
    restore_start=time.monotonic()
    restored_name=p.name+'-restore'
    target=Project(restored_name,folder,json.loads(json.dumps(config).replace(p.name,restored_name)))
    try:
        restore(target.command,pair)
        target.up('postgres','postgres-logs')
        restore_seconds=time.monotonic()-restore_start
        require(target.sql("SELECT mode FROM logs_route")=='paused','backup route')
        require(target.sql("SELECT count(*) FROM ingest_receipts WHERE value_type=-1")=='1002','restored receipts')
        require(new_sql(target,'SELECT max(logid) FROM vm_logs')=='1101','restored second DB')
        require(new_sql(target,'SELECT paused FROM logs_transfer_gate')=='t','restored destination gate')
    finally:
        run(*target.command,'down','-v','--remove-orphans')
    report={}
    for mode in ('local','forward'):
        p.sql(f"UPDATE logs_route SET mode='{mode}',hold_host_deletes=false")
        if mode=='forward':
            new_sql(p,"UPDATE logs_transfer_gate SET paused=false")
            p.up('omny-logs')
        service,user,database=('postgres','omny','omny') if mode=='local' else ('postgres-logs','postgres','omny_logs')
        sql=(ROOT/'OmnyDeploy/verify/logs-query-benchmark.sql').read_text()
        query=run(*p.command,'exec','-T',service,'psql','-XqAt','-v','ON_ERROR_STOP=1','-v',f'hostid={host}',
                  '-v','page_offset=800','-U',user,'-d',database,input=sql,capture_output=True,text=True)
        report[mode]={'sql':json.loads(query.stdout)}
    send('log data',dict(sample_id='ui-after-transfer',source='control',clock=int(time.time()),message='journal after transfer'))
    p.up('omny-frontend')
    run('node',ROOT/'OmnyDeploy/verify/logs-stage1.mjs',port(p,'omny-frontend',80),str(host),'','transfer',
        env=dict(os.environ,STAGE1_PASSWORD=password))
    print(json.dumps(report),flush=True)
    print(json.dumps(dict(inventory=stats,rehearsal_seconds=round(elapsed,2),resume_copy_seconds=round(copy_seconds,3),verify_seconds=round(verify_seconds,3),rollback_seconds=round(rollback_seconds,2),backup_seconds=round(backup_seconds,2),restore_seconds=round(restore_seconds,2),archive_bytes=sum(f.stat().st_size for f in pair.glob('*.tar')),first_logid=1101)),flush=True)


def main():
    name='omny-logs4-test-'+secrets.token_hex(4)
    with tempfile.TemporaryDirectory() as temp:
        folder=Path(temp)
        config=model(folder,name)
        env=dict(os.environ,OMNY_LOGS_IMAGE='omny-logs:stage4',OMNY_SERVER_IMAGE='omny-server:logs-stage4',
                 OMNY_FRONTEND_IMAGE='omny-frontend:logs-stage1')
        prod=run('docker','compose','-f','docker-compose.prod.yml','-f','docker-compose.prod-logs.yml',
                 'config','--format','json',cwd=ROOT/'OmnyDeploy',env=env,capture_output=True,text=True)
        rendered=json.loads(prod.stdout)['services']
        require(set(rendered['postgres-logs']['networks'])=={'logs-storage'} and
                rendered['omny-frontend']['environment']['OMNY_LOGS_ADDRESS']=='omny-server:8080','production wiring')
        services=config['services']
        services['omny-server']['image']=os.getenv('STAND_SERVER_IMAGE','omny-server:logs-stage4')
        services['omny-frontend']['image']=os.getenv('STAND_FRONTEND_IMAGE','omny-frontend:logs-stage1')
        for service in ('omny-logs','logs-migrate','logs-secondary'):
            services[service]['image']=os.getenv('STAND_LOGS_IMAGE','omny-logs:stage4')
        services['omny-server']['ports'].append('127.0.0.1::10051')
        services['omny-server']['environment'].update(LOGS_FORWARD_RPC='omny-logs:9090',LOGS_FORWARD_HTTP='omny-logs:8080')
        with (folder/'server.yaml').open('a') as f:
            f.write('\nagent_tls:\n  accept:\n    mode: cert\n    cert_file: /etc/omny/tls/tls.crt\n'
                    '    key_file: /etc/omny/tls/tls.key\n    ca_file: /etc/omny/tls/ca.crt\n')
        p=Project(name,folder,config)
        try:
            rehearse(p,folder,config)
        except Exception:
            run(*p.command,'logs','--tail','20','omny-server','omny-logs')
            raise
        finally:
            run(*p.command,'down','-v','--remove-orphans')


if __name__=='__main__':
    main()
