#!/usr/bin/env python3
"""Run the supply smoke against caller-owned disposable PostgreSQL/Redis containers."""
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request

from run_local_smoke import write_fixture_config

ROOT = Path(__file__).resolve().parent.parent


def free_port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def mapped_port(container, port):
    endpoint = subprocess.check_output(['docker', 'port', container, f'{port}/tcp'], text=True).strip()
    if not endpoint.startswith('127.0.0.1:') or '\n' in endpoint:
        raise RuntimeError('Fixtures must expose exactly one loopback mapping per port')
    return endpoint


def main():
    pg = os.environ['SUPPLY_SMOKE_PG_CONTAINER']
    redis = os.environ['SUPPLY_SMOKE_REDIS_CONTAINER']
    pgaddr, redisaddr = mapped_port(pg, 5432), mapped_port(redis, 6379)
    public, inner = free_port(), free_port()
    pg_user = os.environ.get('SUPPLY_SMOKE_PG_USER', 'controlplane')
    pg_database = os.environ.get('SUPPLY_SMOKE_PG_DATABASE', 'controlplane')
    env = {
        **os.environ,
        'SUPPLY_SMOKE_BASE_URL': f'http://127.0.0.1:{public}',
        'SUPPLY_SMOKE_INNER_URL': f'http://127.0.0.1:{inner}',
    }
    with open(ROOT / 'migrations/001_schema.sql', 'rb') as schema:
        subprocess.run(['docker', 'exec', '-i', pg, 'psql', '-U', pg_user, '-d', pg_database, '-v', 'ON_ERROR_STOP=1'], stdin=schema, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, check=True)
    local = ROOT.parent / '.local'
    local.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='supply-smoke-', dir=local) as temporary:
        config, fixture_secrets = write_fixture_config(
            Path(temporary), public, inner,
            f'postgres://{pg_user}@{pgaddr}/{pg_database}?sslmode=disable', redisaddr,
        )
        env['SUPPLY_SMOKE_GATEWAY_TOKEN'] = fixture_secrets['callback']
        binary = str(Path(temporary) / 'server')
        subprocess.run(['go', 'build', '-o', binary, './cmd/server'], cwd=ROOT, check=True)
        with tempfile.TemporaryFile(mode='w+') as output:
            process = subprocess.Popen([binary, '--config', str(config)], cwd=temporary, env=env, stdout=output, stderr=output)
            try:
                for _ in range(150):
                    if process.poll() is not None:
                        raise RuntimeError('Fixture server exited during startup')
                    try:
                        with urllib.request.urlopen(env['SUPPLY_SMOKE_BASE_URL'] + '/healthz', timeout=1) as response:
                            if response.status == 200:
                                break
                    except OSError:
                        time.sleep(0.1)
                else:
                    raise RuntimeError('Fixture server did not become healthy')
                subprocess.run([sys.executable, str(ROOT / 'tools/supply_smoke_test.py')], cwd=ROOT, env=env, check=True)
                print('Supply smoke passed on isolated fixtures.', flush=True)
                if env.get('SUPPLY_SMOKE_HOLD') == '1':
                    print('UI fixture URL: ' + env['SUPPLY_SMOKE_BASE_URL'], flush=True)
                    process.wait()
            except Exception:
                output.seek(0)
                log = output.read()
                for value in fixture_secrets.values():
                    log = log.replace(value, "[redacted]")
                print(log[-6000:], file=sys.stderr)
                raise
            finally:
                process.terminate()
                try:
                    process.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()


if __name__ == '__main__':
    main()
