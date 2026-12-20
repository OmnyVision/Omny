"""Coordinated physical Compose backup; restores only into two empty PGDATA volumes."""
import argparse
import contextlib
import hashlib
import json
import signal
import subprocess
import time
from pathlib import Path

if __package__:
    from .restore_pair import restore_archives
else:
    from restore_pair import restore_archives

DATABASES = ('postgres', 'postgres-logs')


def execute(compose, *args, **kwargs):
    return subprocess.run([*compose, *args], check=True, **kwargs)


@contextlib.contextmanager
def gate(compose, service, sql):
    cmd = [*compose, 'exec', '-T', service, 'sh', '-ec',
           'exec psql -XqAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "$POSTGRES_DB"']
    with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as db:
        try:
            db.stdin.write('BEGIN;\n' + sql + ';\n')
            db.stdin.flush()
            if db.stdout.readline().strip() != 't':
                raise RuntimeError(f'{service}: hold the migration barriers before backup')
            yield
        finally:
            db.stdin.close()
            db.wait()


def digest(path):
    with path.open('rb') as f:
        return hashlib.file_digest(f,'sha256').hexdigest()


def backup(compose, folder):
    folder.mkdir(mode=0o700,parents=True,exist_ok=False)
    manifest={'created':time.time(),'archives':{},'state':{}}
    with contextlib.ExitStack() as stack:
        stack.enter_context(gate(compose,'postgres',"""SELECT mode='paused' AND hold_host_deletes AND NOT retention_enabled
           FROM logs_route WHERE singleton FOR SHARE"""))
        stack.enter_context(gate(compose,'postgres-logs','SELECT paused FROM logs_transfer_gate WHERE singleton FOR SHARE'))
        stack.enter_context(gate(compose,'postgres','SELECT revision>=0 FROM logs_catalog_version WHERE singleton FOR SHARE'))
        # No writer may be making a cross-database Claim while the physical
        # archives are taken. Each DB remains available during pg_basebackup.
        states={
            'postgres': """SELECT json_build_object('catalogue_revision',(SELECT revision FROM logs_catalog_version),
                'installation',(SELECT installation_id FROM logs_route),'schema',(SELECT max(version) FROM schema_migrations),'sequence',last_value,'is_called',is_called,
                'log_receipts',(SELECT count(*) FROM ingest_receipts WHERE value_type=-1)) FROM vm_logs_logid_seq""",
            'postgres-logs': """SELECT json_build_object('catalogue_revision',(SELECT revision FROM logs_sync),
                'installed_run',(SELECT installed_run FROM logs_transfer_gate),
                'transfer_epoch',(SELECT to_jsonb(g)->'transfer_epoch' FROM logs_transfer_gate g),
                'extended_receipts',(SELECT count(*) FROM log_receipts WHERE octet_length(sample_id)>128),
                'schema',(SELECT max(version) FROM logs_schema_version),'sequence',last_value,'is_called',is_called,
                'log_receipts',(SELECT count(*) FROM log_receipts)) FROM vm_logs_logid_seq"""}
        has_legacy = execute(compose,'exec','-T','postgres','sh','-ec',
            'exec psql -XqAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "$POSTGRES_DB"',
            input="SELECT to_regclass('public.vm_logs') IS NOT NULL;",text=True,capture_output=True)
        if has_legacy.stdout.strip() == 'f':
            states['postgres'] = """SELECT json_build_object('catalogue_revision',(SELECT revision FROM logs_catalog_version),
                'installation',installation_id,'ownership_generation',to_jsonb(logs_route)->'ownership_generation',
                'schema',(SELECT max(version) FROM schema_migrations),
                'legacy_logs_retired',true) FROM logs_route WHERE singleton"""
        for service in DATABASES:
            result=execute(compose,'exec','-T',service,'sh','-ec',
                'exec psql -XqAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "$POSTGRES_DB"',
                input=states[service]+';',text=True,capture_output=True)
            manifest['state'][service]=json.loads(result.stdout)
            path=folder/(service+'.tar')
            with path.open('xb') as f:
                execute(compose,'exec','-T',service,'sh','-ec',
                        'exec pg_basebackup -U "${POSTGRES_USER:-postgres}" -Ft -D - -X fetch --checkpoint=fast',stdout=f)
            manifest['archives'][service]=digest(path)
    (folder/'pair.json').write_text(json.dumps(manifest,indent=2)+'\n')


def restore(compose, folder):
    with contextlib.ExitStack() as stack:
        archives = {}
        try:
            manifest = json.loads((folder / "pair.json").read_text())
            for service in DATABASES:
                if not isinstance(manifest["state"][service], dict):
                    raise TypeError
                archive = stack.enter_context((folder / (service + ".tar")).open("rb"))
                if hashlib.file_digest(archive, "sha256").hexdigest() != manifest["archives"][service]:
                    raise RuntimeError("backup checksum mismatch for " + service)
                archive.seek(0)
                archives[service] = archive
        except (OSError, KeyError, TypeError, ValueError):
            raise RuntimeError("incomplete or invalid pair manifest or archive") from None
        restore_archives(compose, archives)


if __name__=='__main__':
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('action',choices=['backup','restore'])
    p.add_argument('--project',required=True)
    p.add_argument('--compose',action='append',required=True)
    p.add_argument('--directory',type=Path,required=True)
    a=p.parse_args()
    command=['docker','compose','-p',a.project]
    for file in a.compose:
        command+=['-f',file]
    if a.action == "backup":
        backup(command, a.directory)
    else:
        signal.signal(signal.SIGTERM, signal.default_int_handler)
        try:
            restore(command, a.directory)
        except RuntimeError as error:
            p.exit(1, f"{error}\n")
