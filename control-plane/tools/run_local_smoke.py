#!/usr/bin/env python3
"""Start a temporary local server and run the Compose-backed smoke test."""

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
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def main():
    env = os.environ.copy()
    public_port, internal_port, webhook_port = free_port(), free_port(), free_port()
    env.update({
        "PLATFORM_ENV": "smoke",
        "PLATFORM_BOOTSTRAP_SECRET_ID": "",
        "PLATFORM_AUTH_JWT_SECRET": secrets.token_hex(32),
        "PLATFORM_AUTH_INTERNAL_API_TOKEN": secrets.token_hex(32),
        "PLATFORM_AUTH_MFA_ENCRYPT_KEY": secrets.token_hex(32),
        "PLATFORM_CONFIG_ENCRYPT_KEY": secrets.token_hex(32),
        "PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN": secrets.token_hex(32),
        "PLATFORM_DATA_DATABASE_PRIMARY_DSN": "postgres://controlplane:controlplane@127.0.0.1:15432/controlplane?sslmode=disable",
        "PLATFORM_DATA_DATABASE_ANALYTICS_DSN": "",
        "PLATFORM_DATA_REDIS_ADDR": "127.0.0.1:16379",
        "PLATFORM_DATA_REDIS_PASSWORD": "",
        "PLATFORM_DATA_REDIS_DB": "0",
        "PLATFORM_DATA_REDIS_TLS": "false",
        "PLATFORM_SERVER_PUBLIC_HTTP_ADDR": f"127.0.0.1:{public_port}",
        "PLATFORM_SERVER_INTERNAL_HTTP_ADDR": f"127.0.0.1:{internal_port}",
        "PLATFORM_SERVER_STRIPE_WEBHOOK_HTTP_ADDR": f"127.0.0.1:{webhook_port}",
        "PLATFORM_DATA_MODEL_CATALOG_BASE_URL": "",
        "PLATFORM_DATA_MODEL_CATALOG_API_KEY": "",
        "TURNSTILE_SECRET": "",
        "SMOKE_BASE_URL": f"http://127.0.0.1:{public_port}",
    })
    subprocess.run(["go", "build", "-o", "bin/server", "./cmd/server"], cwd=ROOT, check=True)
    with tempfile.TemporaryFile(mode="w+") as output:
        process = subprocess.Popen(
            [str(ROOT / "bin/server"), "-conf", str(ROOT / "configs")],
            cwd=ROOT, env=env, stdout=output, stderr=output,
        )
        try:
            for _ in range(100):
                if process.poll() is not None:
                    raise RuntimeError("Temporary server exited during startup")
                try:
                    with urllib.request.urlopen(env["SMOKE_BASE_URL"] + "/healthz", timeout=1) as response:
                        if response.status == 200:
                            break
                except OSError:
                    time.sleep(0.1)
            else:
                raise RuntimeError("Temporary server did not become healthy")
            subprocess.run([sys.executable, str(ROOT / "tools/smoke_test.py")], cwd=ROOT, env=env, check=True)
        except Exception:
            output.seek(0)
            # Local fixture logs only; never write generated secrets to a report.
            log = output.read()
            for key, value in env.items():
                if value and any(word in key for word in ("SECRET", "TOKEN", "ENCRYPT_KEY", "DSN")):
                    log = log.replace(value, "[redacted]")
            print(log[-8000:], file=sys.stderr)
            raise
        finally:
            process.terminate()
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


if __name__ == "__main__":
    main()
