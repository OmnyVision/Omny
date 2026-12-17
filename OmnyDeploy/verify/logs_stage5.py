"""Direct agent and proxy delivery with durable replay, without a forwarding adapter."""
import json
import os
from pathlib import Path
import secrets
import tempfile
import socket
import time
from urllib.error import URLError
from urllib.request import Request, urlopen

from logs_stage1 import new_sql, port, request
from logs_stage2 import model
from logs_proxy_ack import observe_proxy
from logs_stage3 import agent_replay, proxy_replay, free_port, process
from stand import Project, ROOT, bootstrap, require, run, until


def logs_port():
    # Keep the advertised address stable through container restarts. Stay
    # below the ephemeral range used by Docker and outgoing test clients.
    for _ in range(100):
        port = 18000 + secrets.randbelow(12000)
        with socket.socket() as sock:
            try:
                sock.bind(('127.0.0.1', port))
            except OSError:
                continue
            return port
    raise RuntimeError('no free test port for Logs')


def ready(address):
    try:
        with urlopen(f'http://{address}/readyz', timeout=2) as reply:
            return reply.status == 200
    except URLError:
        return False


def frontend_pages(p, host):
    p.up('omny-frontend')
    origin = port(p, 'omny-frontend', 80)
    clock = int(time.time())
    new_sql(p, f"""INSERT INTO vm_logs(hostid,source,clock,message)
        SELECT {host}, 'page-test', {clock}, n::text FROM generate_series(1,42) AS n""")
    for offset in (0, 20, 40, 0):
        path = f'/api/v1/logs?hostid={host}&source=page-test&limit=20&offset={offset}'
        status, page = request(origin, path, p.token)
        expected = list(range(42-offset, max(0, 22-offset), -1))
        require(status == 200 and page['total'] == 42 and
                [int(row['message']) for row in page['result']] == expected, 'unstable log page')
    print('Frontend pages 1/2/3/1 with equal timestamps OK', flush=True)


def independent_services(p, folder):
    run(*p.command, 'stop', 'omny-logs')
    p.connect()
    server_url = port(p, 'omny-server', 8080)
    report_addr = f'127.0.0.1:{free_port()}'
    with process(folder, 'webservice', dict(listen=report_addr, server_url=server_url)):
        until(lambda: ready(report_addr))
        request = Request(f'http://{report_addr}/reports/hosts',
                          headers={'Authorization': 'Bearer ' + p.token})
        with urlopen(request, timeout=30) as reply:
            pdf = reply.read()
            require(pdf.startswith(b'%PDF-') and b'%%EOF' in pdf, 'incomplete hosts report')

    hosts = p.request('/hosts')
    host = next(h for h in hosts if h['name'] == 'stage1-other')
    item = p.request('/items', dict(hostid=host['hostid'], name='trap', key='fixture.trap',
                                    type=2, value_type=3, delay='5'))['itemid']
    trap_addr = f'127.0.0.1:{free_port()}'
    health = f'127.0.0.1:{free_port()}'
    cert = folder / 'agent'
    oid = '1.3.6.1.4.1.55555.1'
    config = dict(grpc_listen=f'127.0.0.1:{free_port()}', snmptrap_listen=trap_addr,
                  health_listen=health, traps=dict(server=f'127.0.0.1:{p.port(10051)}',
                      queue_path=str(folder / 'gateway.db'), rules=[dict(source='127.0.0.1',
                      oid=oid, host='stage1-other', key='fixture.trap', type='uint')],
                      tls=dict(mode='cert', server_name='omny-server', ca_file=str(cert/'ca.crt'),
                               cert_file=str(cert/'tls.crt'), key_file=str(cert/'tls.key'))))
    with process(folder, 'gateway', config):
        until(lambda: ready(health))
        run('snmptrap', '-v', '2c', '-c', 'public', 'udp:' + trap_addr, '', oid, oid, 'u', '41',
            env=dict(os.environ, MIBS='', SNMP_PERSISTENT_DIR=str(folder)))
        until(lambda: p.sql(f'SELECT count(*) FROM history_uint WHERE itemid={item} AND value=41') == '1')

    # Use a separate source schema so the import cannot read its own destination rows.
    clock = int(time.time()) - 120
    p.sql(f"""CREATE SCHEMA fixture;
        CREATE TABLE fixture.history(itemid bigint, clock bigint, ns int, value float8);
        CREATE TABLE fixture.history_uint(itemid bigint, clock bigint, ns int, value numeric);
        INSERT INTO fixture.history_uint VALUES (1,{clock},3,42)""")
    mapping = folder / 'mapping.json'
    mapping.write_text(json.dumps({'items': {'1': item}}))
    postgres_port = port(p, 'postgres', 5432).rsplit(':', 1)[1]
    dsn = f'host=127.0.0.1 port={postgres_port} user=omny dbname=omny sslmode=disable search_path=fixture'
    run(folder / 'omny-migrate', 'history', '--zabbix-dsn', dsn, '--omny-url', server_url,
        '--mapping', mapping, '--checkpoint', folder / 'checkpoint.json',
        '--from', str(clock), '--till', str(clock + 1),
        env=dict(os.environ, OMNY_TOKEN=p.token, PGPASSWORD=os.environ['POSTGRES_PASSWORD']))
    require(p.sql(f'SELECT count(*) FROM history_uint WHERE itemid={item} AND clock={clock} AND ns=3 AND value=42')
            == '1', 'history import missing')
    print('OmnyLogs stopped: PDF report, SNMP trap delivery and history import OK', flush=True)


def main(clients=ROOT, receivers=None, upgrade=False, after_replay=None):
    name = 'omny-direct-' + secrets.token_hex(4)
    with tempfile.TemporaryDirectory() as temp:
        folder = Path(temp)
        mixed = clients != ROOT or receivers is not None
        services_to_build = ('agent', 'proxy') if mixed else ('agent', 'proxy', 'webservice', 'gateway', 'migrate')
        replacement = folder / 'upgrade' if upgrade else None
        if replacement:
            replacement.mkdir()
        for service in services_to_build:
            run('go', 'build', '-o', folder / ('omny-' + service), './cmd/omny-' + service,
                cwd=clients / ('Omny' + service.title()))
            if replacement:
                observer = observe_proxy(folder) if service == 'proxy' else []
                run('go', 'build', *observer, '-o', replacement / ('omny-' + service), './cmd/omny-' + service,
                    cwd=ROOT / ('Omny' + service.title()))
        config = model(folder, name)
        agent_port, proxy_port = logs_port(), logs_port()
        while proxy_port == agent_port:
            proxy_port = logs_port()
        agent_address = f'127.0.0.1:{agent_port}'
        services = config['services']
        services['omny-frontend']['image'] = os.getenv('STAND_FRONTEND_IMAGE', 'omny-frontend:logs-stage1')
        logs = services['omny-logs']
        logs['environment']['LOGS_ADAPTER_FINGERPRINT'] = ''
        logs['ports'] = [f'{agent_address}:10051', f'127.0.0.1:{proxy_port}:9090']
        for service in ('omny-logs', 'logs-migrate'):
            services[service]['image'] = os.getenv('STAND_LOGS_IMAGE', 'omny-logs:stage4')
        server = services['omny-server']
        server['image'] = os.getenv('STAND_SERVER_IMAGE', 'omny-server:logs-stage5')
        if receivers:
            server['image'], logs['image'] = receivers
            services['logs-migrate']['image'] = logs['image']
        server['healthcheck']['start_period'] = '60s'
        server['ports'].append('127.0.0.1::10051')
        path = folder / 'server.yaml'
        source = path.read_text().replace('name: stage2-proxy}', f'name: stage2-proxy, logs_address: "127.0.0.1:{proxy_port}"}}')
        path.write_text(source + f'\nagent_logs_addresses:\n  stage1-other: "{agent_address}"\n'
            'agent_tls:\n  accept:\n    mode: cert\n    cert_file: /etc/omny/tls/tls.crt\n'
            '    key_file: /etc/omny/tls/tls.key\n    ca_file: /etc/omny/tls/ca.crt\n')
        p = Project(name, folder, config)
        try:
            p.up('omny-server')
            bootstrap(p, secrets.token_hex(16))
            host, _ = p.host_item('stage1-main', 'stage1-metric', 7)
            p.host_item('stage1-other', 'agent.ping', 7)
            p.sql(f'UPDATE hosts SET proxyid=77 WHERE hostid={host}')
            run(*p.command, 'restart', 'omny-server')
            p.up('omny-server', 'omny-logs')
            p.sql("UPDATE logs_route SET mode='paused'")
            agent_replay(p, folder, agent_address, replacement)
            proxy_replay(p, folder, outage_host_id=None if receivers else host,
                         replacement=replacement, check_ownership=upgrade)
            if after_replay:
                after_replay(p, folder, config)
            if mixed:
                return
            require(p.sql("SELECT to_regclass('public.vm_logs') IS NULL") == 't', 'legacy log write')
            frontend_pages(p, host)
            independent_services(p, folder)
        finally:
            run(*p.command, 'down', '-v', '--remove-orphans')


if __name__ == '__main__':
    main()
