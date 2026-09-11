#!/usr/bin/env python3
"""Run the supply smoke against caller-owned disposable PostgreSQL/Redis containers."""
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request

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
    env = {key: value for key, value in os.environ.items() if not key.startswith(('PLATFORM_', 'TURNSTILE_', 'OTEL_'))}
    env.update({
        'PLATFORM_ENV': 'smoke', 'PLATFORM_BOOTSTRAP_SECRET_ID': '',
        'PLATFORM_AUTH_JWT_SECRET': secrets.token_hex(32),
        'PLATFORM_AUTH_INTERNAL_API_TOKEN': secrets.token_hex(32),
        'PLATFORM_CONFIG_ENCRYPT_KEY': secrets.token_hex(32),
        'PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN': secrets.token_hex(32),
        'PLATFORM_DATA_DATABASE_PRIMARY_DSN': f'postgres://{pg_user}@{pgaddr}/{pg_database}?sslmode=disable',
        'PLATFORM_DATA_DATABASE_ANALYTICS_DSN': '',
        'PLATFORM_DATA_REDIS_ADDR': redisaddr, 'PLATFORM_DATA_REDIS_PASSWORD': '',
        'PLATFORM_DATA_REDIS_DB': '0', 'PLATFORM_DATA_REDIS_TLS': 'false',
        'PLATFORM_SERVER_PUBLIC_HTTP_ADDR': f'127.0.0.1:{public}',
        'PLATFORM_SERVER_INTERNAL_HTTP_ADDR': f'127.0.0.1:{inner}',
        'PLATFORM_DATA_MODEL_CATALOG_BASE_URL': '', 'PLATFORM_DATA_MODEL_CATALOG_API_KEY': '',
        'PLATFORM_DATA_PROVIDER_UPSTREAM_ALLOWED_HOSTS': '1.1.1.1',
        'SUPPLY_SMOKE_BASE_URL': f'http://127.0.0.1:{public}',
        'SUPPLY_SMOKE_INNER_URL': f'http://127.0.0.1:{inner}',
    })
    env['SUPPLY_SMOKE_GATEWAY_TOKEN'] = env['PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN']
    with open(ROOT / 'migrations/001_schema.sql', 'rb') as schema:
        subprocess.run(['docker', 'exec', '-i', pg, 'psql', '-U', pg_user, '-d', pg_database, '-v', 'ON_ERROR_STOP=1'], stdin=schema, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, check=True)
    local = ROOT.parent / '.local'
    local.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='supply-smoke-', dir=local) as temporary:
        binary = str(Path(temporary) / 'server')
        subprocess.run(['go', 'build', '-o', binary, './cmd/server'], cwd=ROOT, check=True)
        with tempfile.TemporaryFile(mode='w+') as output:
            process = subprocess.Popen([binary, '-conf', str(ROOT / 'configs')], cwd=temporary, env=env, stdout=output, stderr=output)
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
                for key, value in env.items():
                    if value and any(word in key for word in ('SECRET', 'TOKEN', 'ENCRYPT_KEY', 'DSN')):
                        log = log.replace(value, '[redacted]')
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
