"""End-to-end stage-2 test. All certificates, volumes and port mappings are disposable."""
import copy
import hashlib
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import ssl
import time
import subprocess
import tempfile

from logs_stage1 import new_sql, port, request
from stand import DEPLOY, Project, bootstrap, output, require, run, until

ROOT = DEPLOY.parent


def identities(directory, extra=()):
    def openssl(*args):
        run('openssl', *args, cwd=directory, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    openssl('req','-x509','-newkey','rsa:2048','-nodes','-days','1','-subj','/CN=stage2-ca',
            '-addext','basicConstraints=critical,CA:TRUE','-addext','keyUsage=critical,keyCertSign,cRLSign',
            '-keyout','ca.key','-out','ca.crt')
    fingerprints = {}
    for name in ('omny-server','omny-logs','agent','proxy',*extra):
        folder = directory / name
        folder.mkdir()
        shutil.copy(directory/'ca.crt',folder/'ca.crt')
        openssl('req','-new','-newkey','rsa:2048','-nodes','-subj','/CN='+name,
                '-keyout',name+'/tls.key','-out',name+'.csr')
        (directory/'extensions').write_text('basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\n'
            +'authorityKeyIdentifier=keyid,issuer\nsubjectAltName=DNS:'+name+(',IP:127.0.0.1' if name=='omny-logs' else '')+'\nextendedKeyUsage=serverAuth,clientAuth\n')
        openssl('x509','-req','-in',name+'.csr','-CA','ca.crt','-CAkey','ca.key','-CAcreateserial',
                '-days','1','-extfile','extensions','-out',name+'/tls.crt')
        # The enclosing TemporaryDirectory is user-only. Mount only each leaf's directory.
        (folder/'tls.key').chmod(0o444)
        der = subprocess.check_output(['openssl','x509','-in',folder/'tls.crt','-outform','DER'])
        fingerprints[name] = hashlib.sha256(der).hexdigest()
    return fingerprints


def model(directory, name, ids=None):
    if ids is None:
        ids=identities(directory)
    source=(DEPLOY/'config/omny-server.yaml').read_text()
    source+='\ntls:\n  mode: cert\n  cert_file: /etc/omny/tls/tls.crt\n  key_file: /etc/omny/tls/tls.key\n  ca_file: /etc/omny/tls/ca.crt\n'
    source+=f'logs_control_fingerprint: "{ids["omny-logs"]}"\n'
    source+=f'proxy_bindings:\n  "{ids["proxy"]}": {{id: 77, name: stage2-proxy}}\n'
    source+='ingest_sources:\n'
    for who in ('agent','proxy'):
        source+=f'  "{ids[who]}": [stage1-main, stage1-other]\n'
    config=directory/'server.yaml'
    config.write_text(source)
    os.environ.update(LOGS_SERVER_CONFIG=str(config),LOGS_SERVER_TLS_DIR=str(directory/'omny-server'),
                      LOGS_TLS_DIR=str(directory/'omny-logs'),LOGS_ADAPTER_FINGERPRINT=ids['omny-server'],
                      POSTGRES_USER='omny',POSTGRES_DB='omny')
    for key in ('JWT_SECRET','POSTGRES_PASSWORD','LOGS_ADMIN_PASSWORD','LOGS_READER_PASSWORD',
                'LOGS_MIGRATOR_PASSWORD','LOGS_WRITER_PASSWORD'):
        os.environ[key]=secrets.token_hex(24)
    files=['docker-compose.yml','docker-compose.logs.yml','docker-compose.logs-ingest.yml']
    args=[part for file in files for part in ('-f',str(DEPLOY/file))]
    config=json.loads(output('docker','compose','-p',name,*args,'config','--format','json'))
    services=config['services']
    ports={'omny-server':[8080,9090],'omny-logs':[8080,10051,9090],'omny-frontend':[80],
           'postgres':[5432],'postgres-logs':[5432],'nats':[],'logs-migrate':[],'logs-writer-role':[]}
    for key in list(services):
        if key not in ports:
            del services[key]
            continue
        service=services[key]
        service.pop('container_name',None)
        service['ports']=[f'127.0.0.1::{p}' for p in ports[key]]
    for key in ('omny-logs','logs-migrate'):
        services[key]['image']='omny-logs:stage2'
    services['omny-server']['image']='omny-server:logs-stage2'
    services['omny-frontend']['image']='omny-frontend:logs-stage1'
    replica=copy.deepcopy(services['omny-logs'])
    replica.pop('ports')
    services['logs-secondary']=replica
    return config


def process_crash(p, folder, after_claim):
    # Hold the database operation at a known boundary. TCP closes without an ACK
    # when the receiver dies. On restart the sender reuses the original ID.
    record = 'kill-after-claim' if after_claim else 'kill-before-claim'
    service, user, database, table = (
        ('postgres-logs','postgres','omny_logs','vm_logs') if after_claim
        else ('postgres','omny','omny','sample_owners'))
    tls = ssl.create_default_context(cafile=str(folder/'agent/ca.crt'))
    tls.load_cert_chain(folder/'agent/tls.crt',folder/'agent/tls.key')
    body = json.dumps({'request':'log data','host':'stage1-main','batch_id':record,
                       'data':[{'sample_id':record,'message':record,'clock':int(time.time())}]}).encode() + b'\n'
    def connect():
        tcp_port=int(port(p,'omny-logs',10051).rsplit(':',1)[1])
        return tls.wrap_socket(socket.create_connection(('127.0.0.1',tcp_port),timeout=10),
                               server_hostname='omny-logs')
    check_db = (lambda q:new_sql(p,q)) if after_claim else p.sql
    lock_query=f"SELECT count(*) FROM pg_locks WHERE relation='{table}'::regclass AND NOT granted"
    with subprocess.Popen([*p.command,'exec','-T',service,'psql','-XqAt','-v','ON_ERROR_STOP=1',
                           '-U',user,'-d',database],text=True,stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE) as lock:
        lock.stdin.write(f'BEGIN; LOCK TABLE {table} IN SHARE MODE;\n\\echo held\n')
        lock.stdin.flush()
        require(lock.stdout.readline().strip()=='held','fixture lock failed')
        try:
            with connect() as sock:
                sock.sendall(body)
                until(lambda:int(check_db(lock_query))>0,8)
                require(p.sql(f"SELECT count(*) FROM sample_owners WHERE sample_id='{record}'")
                        ==('1' if after_claim else '0'),'unexpected crash boundary')
                run(*p.command,'kill','-s','SIGKILL','omny-logs')
                try:
                    ack=sock.recv(256)
                except (ConnectionResetError, ssl.SSLError):
                    ack=b''
                require(not ack,'unexpected ACK before commit')
        finally:
            lock.stdin.close()
    require(new_sql(p,f"SELECT count(*) FROM log_receipts WHERE sample_id='{record}'")=='0',
            'uncommitted receipt survived process death')
    p.up('omny-logs')
    with connect() as sock:
        sock.sendall(body)
        ack=json.loads(sock.makefile('rb').readline())
        require(ack['results']==[{'sample_id':record,'status':'stored'}],'retry after crash')
    require(new_sql(p,f"SELECT count(*) FROM vm_logs WHERE sample_id='{record}'")=='1','lost replay')
    print(record,'OK',flush=True)


def ingest_fixture(p, folder):
    p.up('omny-server')
    password=secrets.token_hex(16)
    bootstrap(p,password)
    host,_=p.host_item('stage1-main','stage1-metric',7)
    other,_=p.host_item('stage1-other','other-metric',7)
    p.sql(f'UPDATE hosts SET proxyid=77 WHERE hostid={host}')
    run(*p.command,'restart','omny-server')
    p.up('omny-logs','logs-secondary')
    def address(service,internal):
        return port(p,service,internal).split('//')[1]
    server_dsn='postgres://omny:'+os.environ['POSTGRES_PASSWORD']+'@'+address('postgres',5432)+'/omny?sslmode=disable'
    logs_dsn='postgres://postgres:'+os.environ['LOGS_ADMIN_PASSWORD']+'@'+address('postgres-logs',5432)+'/omny_logs?sslmode=disable'
    env=dict(os.environ,STAGE2_CERTS=str(folder), STAGE2_HOST=str(host),STAGE2_TCP=address('omny-logs',10051),
             STAGE2_RPC=address('omny-logs',9090),STAGE2_SERVER_RPC=address('omny-server',9090),
             STAGE2_TOKEN=p.token,STAGE2_HTTP=port(p,'omny-logs',8080),
             STAGE2_SERVER_DSN=server_dsn,STAGE2_LOGS_DSN=logs_dsn)
    return env, password, host, other, address


def verify(p, folder):
    p.up("omny-frontend")
    env,password,host,other,address=ingest_fixture(p, folder)
    def test(case):
        run('go','test','-count=1','-v','-timeout','90s','-run','^'+case+'$','./verify',env=env,cwd=ROOT/'OmnyLogs',timeout=200)
    test('TestNetworkIngest')
    run('node',str(DEPLOY/'verify/logs-stage1.mjs'),port(p,'omny-frontend',80),str(host),str(other),'healthy',
        env=dict(os.environ,STAGE1_PASSWORD=password),timeout=100)
    for after_claim in (False,True):
        process_crash(p,folder,after_claim)
    run(*p.command,'restart','omny-logs')
    p.up('omny-logs','logs-secondary')
    env.update(STAGE2_TCP=address('omny-logs',10051),STAGE2_HTTP=port(p,'omny-logs',8080),STAGE2_RPC=address('omny-logs',9090))
    test('TestAfterRestart')
    run(*p.command,'stop','omny-server')
    require(request(env['STAGE2_HTTP'],f'/api/v1/logs?hostid={host}',p.token)[0]==503,'catalogue outage not surfaced')
    test('TestControlOutage')


def main():
    name='omny-logs2-test-'+secrets.token_hex(4)
    with tempfile.TemporaryDirectory() as temp:
        folder=Path(temp)
        p=Project(name,folder,model(folder,name))
        try:
            verify(p,folder)
        finally:
            run(*p.command,'down','-v','--remove-orphans')


if __name__=='__main__':
    main()
