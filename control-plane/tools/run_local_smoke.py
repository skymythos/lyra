#!/usr/bin/env python3
"""Start a temporary local server and run the Compose-backed smoke test."""

from contextlib import ExitStack
import os
from pathlib import Path
import shutil
import secrets
import subprocess
import sys
import tempfile
import time
import urllib.request

from fixture_ports import reserve_port

ROOT = Path(__file__).resolve().parent.parent


def write_fixture_config(directory, public_port, internal_port, postgres_dsn, redis_addr):
    secrets_by_name = {
        "jwt": secrets.token_hex(32),
        "internal": secrets.token_hex(32),
        "key": secrets.token_hex(32),
        "callback": secrets.token_hex(32),
        "dsn": postgres_dsn,
    }
    for name, value in secrets_by_name.items():
        path = directory / name
        with os.fdopen(os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "w") as file:
            file.write(value)
    for name in ("supply_provider_templates.yaml", "manufacturers.yaml"):
        shutil.copyfile(ROOT / "configs" / name, directory / name)
    config_path = directory / "control-plane.yaml"
    config_path.write_text(f"""version: 1
environment: test
server:
  public_http:
    addr: "127.0.0.1:{public_port}"
  internal_http:
    addr: "127.0.0.1:{internal_port}"
auth:
  jwt_secret_file: jwt
  internal_api_token_file: internal
config_encrypt_key_file: key
data:
  database:
    primary_dsn_file: dsn
  redis:
    addr: "{redis_addr}"
  gateway_internal:
    callback_token_file: callback
""", encoding="utf-8")
    return config_path, secrets_by_name


def compose_address(service, port):
    address = subprocess.check_output(
        ["docker", "compose", "port", service, str(port)], cwd=ROOT, text=True
    ).strip()
    host, _, number = address.partition(":")
    if host != "127.0.0.1" or not number.isdecimal() or not 0 < int(number) <= 65535:
        raise RuntimeError(f"Expected one loopback port for {service}")
    return address


def main():
    with ExitStack() as stack, tempfile.TemporaryDirectory() as temporary, tempfile.TemporaryFile(mode="w+") as output:
        binary = Path(temporary) / "server"
        subprocess.run(["go", "build", "-o", str(binary), "./cmd/server"], cwd=ROOT, check=True)
        public_port, internal_port = reserve_port(stack), reserve_port(stack)
        env = {**os.environ, "SMOKE_BASE_URL": f"http://127.0.0.1:{public_port}"}
        config, fixture_secrets = write_fixture_config(
            Path(temporary), public_port, internal_port,
            f"postgres://controlplane:controlplane@{compose_address('postgres', 5432)}/controlplane?sslmode=disable",
            compose_address("redis", 6379),
        )
        process = subprocess.Popen(
            [str(binary), "--config", str(config)],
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
            log = output.read()
            for value in fixture_secrets.values():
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
