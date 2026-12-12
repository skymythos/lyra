#!/usr/bin/env python3
"""Create local file-based deployment configuration and credentials."""

import argparse
import fcntl
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import sys
import tempfile
from contextlib import contextmanager
from urllib.parse import quote

import yaml

ROOT = Path(__file__).resolve().parent.parent
DEPLOYMENT = ROOT / ".local" / "deployment"
LAYOUTS = ("all", "split", "gateway-only")
PORTS = {
    "CONTROL_PLANE_PORT": 18888, "CONTROL_PLANE_INTERNAL_PORT": 18889,
    "GATEWAY_PORT": 8080, "GATEWAY_METRICS_PORT": 9090,
    "LYRA_ENGINE_PORT": 8082, "LYRA_INTERNAL_PORT": 8081,
    "POSTGRES_PORT": 15432, "REDIS_PORT": 16379, "VITE_PORT": 5173,
}
LEGACY_SECRETS = {
    "POSTGRES_PASSWORD": "postgres-password",
    "REDIS_PASSWORD": "redis-password",
    "PLATFORM_AUTH_JWT_SECRET": "jwt",
    "PLATFORM_AUTH_INTERNAL_API_TOKEN": "internal-api",
    "PLATFORM_CONFIG_ENCRYPT_KEY": "config-encryption",
    "PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN": "gateway-callback",
    "LYRA_ENGINE_TOKEN": "engine-token",
    "LYRA_GATEWAY_TOKEN": "gateway-token",
    "LYRA_DELEGATION_KEY": "delegation-key",
}
DICTIONARIES = ("manufacturers.yaml", "supply_provider_templates.yaml")


def load_yaml(path):
    try:
        value = yaml.safe_load(path.read_text())
    except yaml.YAMLError:
        raise RuntimeError(f"Invalid YAML file: {path}") from None
    if not isinstance(value, dict):
        raise RuntimeError(f"Expected a mapping in {path}")
    return value


def active_config(deployment=DEPLOYMENT):
    current = deployment / "current"
    if not current.is_dir():
        raise RuntimeError(f"Missing deployment configuration at {current}. Run make init or migrate the existing configuration.")
    return current.resolve()


def layout_of(config):
    mode = config.get("mode", "ai-gateway")
    if mode == "all" and "remote" not in config:
        return "all"
    if mode in ("gateway", "ai-gateway"):
        return "split" if "remote" in config else "gateway-only"
    raise RuntimeError("gateway.yaml must select all, ai-gateway or the compatible gateway mode")


def write_missing(path, content, *, mode=0o600):
    try:
        descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    except FileExistsError:
        if path.is_symlink() or not path.is_file():
            raise RuntimeError(f"Expected a regular file at {path}") from None
        return False
    with os.fdopen(descriptor, "w") as stream:
        stream.write(content)
        stream.flush()
        os.fchmod(stream.fileno(), mode)
        os.fsync(stream.fileno())
    return True


def write_config(path, data, *, mode=0o600):
    return write_missing(path, yaml.safe_dump(data, sort_keys=False), mode=mode)


@contextmanager
def deployment_lock(deployment):
    deployment.mkdir(parents=True, exist_ok=True, mode=0o700)
    fd = os.open(deployment / ".lock", os.O_WRONLY | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "w") as stream:
        fcntl.flock(stream, fcntl.LOCK_EX)
        yield


def activate(deployment, candidate):
    target = candidate.resolve()
    if target.parent != (deployment / "versions").resolve():
        raise RuntimeError("The candidate must be under the deployment versions directory")
    current = deployment / "current"
    if current.exists() and not current.is_symlink():
        raise RuntimeError(f"Expected an activation link at {current}")
    link = deployment / (".activate-" + secrets.token_hex(8))
    link.symlink_to(target.relative_to(deployment.resolve()))
    os.replace(link, current)


def new_candidate(deployment):
    versions = deployment / "versions"
    versions.mkdir(exist_ok=True, mode=0o700)
    return Path(tempfile.mkdtemp(dir=versions, prefix="files-"))


def configurations(layout, settings, native=False):
    port = PORTS | {key: int(settings[key]) for key in PORTS if key in settings}
    here = "127.0.0.1" if native else "0.0.0.0"
    base = "127.0.0.1" if native else "control-plane"
    gateway_host = "127.0.0.1" if native else "gateway"
    engine_host = "127.0.0.1" if native else "lyra-engine"
    redis_address = f"127.0.0.1:{port['REDIS_PORT']}" if native else "redis:6379"
    control_url = f"http://{base}:{port['CONTROL_PLANE_INTERNAL_PORT'] if native else 18889}"
    gw_port = port["GATEWAY_PORT"] if native else 8080
    cp_port = port["CONTROL_PLANE_PORT"] if native else 18888
    cp_internal = port["CONTROL_PLANE_INTERNAL_PORT"] if native else 18889
    engine_port = port["LYRA_ENGINE_PORT"] if native else 8082
    gateway_callback_port = port["LYRA_INTERNAL_PORT"] if native else 8081
    secret_root = "../secrets" if native else "/run/secrets/lyra"

    def secret(name):
        return secret_root + "/" + name

    redis = {"addr": redis_address, "password_file": secret("redis-password")}
    env = "local" if native else "production"
    console_default = "http://localhost:" + str(port["CONTROL_PLANE_PORT"])
    console = settings.get("CONSOLE_ORIGIN", console_default)
    vite = str(port["VITE_PORT"])
    allowed_origins = f"http://localhost:{vite},http://127.0.0.1:{vite}" if native else console
    control = {
        "version": 1, "environment": env,
        "server": {
            "public_http": {"addr": f"{here}:{cp_port}", "cors_allowed_origins": allowed_origins},
            "internal_http": {"addr": f"{here}:{cp_internal}"},
        },
        "console": {"site_url": console},
        "auth": {"jwt_secret_file": secret("jwt"), "internal_api_token_file": secret("internal-api")},
        "config_encrypt_key_file": secret("config-encryption"),
        "data": {
            "database": {"primary_dsn_file": secret("native-postgres-dsn" if native else "postgres-dsn")},
            "redis": redis.copy(),
            "gateway_internal": {"base_url": f"http://{gateway_host}:{gw_port}",
                                 "callback_token_file": secret("gateway-callback")},
        },
        "log": {"stdout": True, "level": "info"},
    }
    if native:
        control["console"]["dev_proxy_url"] = f"http://127.0.0.1:{vite}"
    gateway = {
        "version": 1, "mode": "all" if layout == "all" else "ai-gateway",
        "gateway": {"listen": f"{here}:{gw_port}",
                    "instance_prefix": settings.get("GATEWAY_INSTANCE_ID", "local-gateway" if native else "compose-gateway")},
        "redis": redis.copy(),
        "control_plane": {"base_url": control_url, "callback_token_file": secret("gateway-callback")},
        "log": {"level": "info"},
        "observability": {"metrics_listen": f"{here}:{port['GATEWAY_METRICS_PORT'] if native else 9090}"},
    }
    engine_config = {
        "catalog_token_file": secret("internal-api"),
        "report_token_file": secret("gateway-callback"),
        "report_dir": str(ROOT / ".local" / "lyra-report-outbox") if native else "/var/lib/lyra-engine/reports",
    }
    if layout != "gateway-only":
        gateway["gateway"]["delegation_key_file"] = secret("delegation-key")
    outputs = {"control-plane.yaml": control, "gateway.yaml": gateway}
    if layout == "all":
        gateway["engine"] = engine_config
    if layout == "split":
        remote_tokens = {"engine_token_file": secret("engine-token"), "gateway_token_file": secret("gateway-token")}
        gateway["remote"] = {
            "engine_url": f"http://{engine_host}:{engine_port}",
            "callback_listen": f"{here}:{gateway_callback_port}",
            **remote_tokens,
        }
        outputs["engine.yaml"] = {
            "version": 1, "mode": "lyra-engine", "redis": redis.copy(),
            "control_plane": {"base_url": control_url},
            "engine": {"listen": f"{here}:{engine_port}", **engine_config},
            "remote": {"gateway_url": f"http://{gateway_host}:{gateway_callback_port}", **remote_tokens},
            "log": {"level": "info"},
        }
    return outputs


def compose_settings(settings):
    return {
        "project_name": settings.get("COMPOSE_PROJECT_NAME", "ai-gateway"),
        "bind_address": settings.get("BIND_ADDR", "127.0.0.1"),
        "ports": {key: int(settings.get(key, PORTS[key])) for key in (
            "CONTROL_PLANE_PORT", "GATEWAY_PORT", "POSTGRES_PORT", "REDIS_PORT"
        )},
        "images": {name: settings[key] for name, key in (
            ("postgres", "POSTGRES_IMAGE"), ("redis", "REDIS_IMAGE"), ("control-plane", "CONTROL_PLANE_IMAGE"),
            ("gateway", "GATEWAY_IMAGE"), ("caddy", "CADDY_IMAGE")
        ) if settings.get(key)},
    }


def redis_config(password):
    if any(ord(char) < 32 for char in password):
        raise RuntimeError("Redis passwords cannot contain control characters")
    return "appendonly yes\nrequirepass " + json.dumps(password, ensure_ascii=False) + "\n"


def generate(directory, layout, settings, credentials, *, customize=None):
    store = directory / "secrets"
    store.mkdir(exist_ok=True, mode=0o700)
    for name, value in credentials.items():
        write_missing(store / name, value + "\n")
    password = (store / "postgres-password").read_text().rstrip("\n")
    for name, address in (
        ("postgres-dsn", "postgres:5432"),
        ("native-postgres-dsn", f"127.0.0.1:{settings.get('POSTGRES_PORT', PORTS['POSTGRES_PORT'])}"),
    ):
        write_missing(store / name, f"postgres://controlplane:{quote(password, safe='')}@{address}/controlplane?sslmode=disable\n")
    write_missing(store / "redis.conf", redis_config((store / "redis-password").read_text().rstrip("\n")))
    for target in ("compose", "native"):
        config = directory / target
        config.mkdir(exist_ok=True, mode=0o700)
        files = configurations(layout, settings, native=(target == "native"))
        if customize:
            customize(target, files, store)
        for name, item in files.items():
            # Non-root containers read only their role YAML, never the host secrets directory.
            write_config(config / name, item, mode=0o644 if target == "compose" else 0o600)
    compose = directory / "compose"
    write_config(compose / "settings.yaml", compose_settings(settings))
    if settings.get("CONSOLE_DOMAIN") or settings.get("GATEWAY_DOMAIN"):
        domains = [settings.get(key, "") for key in ("CONSOLE_DOMAIN", "GATEWAY_DOMAIN")]
        if not all(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.-]*", domain) for domain in domains):
            raise RuntimeError("CONSOLE_DOMAIN and GATEWAY_DOMAIN must be valid hostnames")
        write_missing(compose / "Caddyfile", f"{domains[0]} {{\n    reverse_proxy control-plane:18888\n}}\n\n"
                      f"{domains[1]} {{\n    reverse_proxy gateway:8080 {{\n        flush_interval -1\n    }}\n}}\n")
    native = directory / "native"
    for name in DICTIONARIES:
        write_missing(native / name, (ROOT / "control-plane" / "configs" / name).read_text())
    console_dev = {
        "port": int(settings.get("VITE_PORT", PORTS["VITE_PORT"])),
        "platformProxyTarget": f"http://127.0.0.1:{settings.get('CONTROL_PLANE_PORT', PORTS['CONTROL_PLANE_PORT'])}",
    }
    write_missing(native / "console.dev.json", json.dumps(console_dev, indent=2) + "\n")


def required_credentials(layout):
    common = {"postgres-password", "redis-password", "jwt", "internal-api", "config-encryption", "gateway-callback"}
    if layout != "gateway-only":
        common.add("delegation-key")
    if layout == "split":
        common.update(("engine-token", "gateway-token"))
    return common


def initialize(deployment=DEPLOYMENT, layout=None, settings=None):
    with deployment_lock(deployment):
        if (deployment / "current").exists():
            directory = active_config(deployment)
            existing = load_yaml(directory / "compose" / "gateway.yaml")
            selected = layout_of(existing)
            if layout is not None and layout != selected:
                raise RuntimeError("The active gateway.yaml selects a different layout")
            if settings:
                raise RuntimeError("An existing deployment should update TLS hosts in its Caddyfile and control-plane.yaml")
            store = directory / "secrets"
            missing = sorted(name for name in required_credentials(selected) if not (store / name).is_file())
            if missing:
                raise RuntimeError("Recover missing deployment credentials from the existing configuration: " + ", ".join(missing))
            return False
        if deployment == DEPLOYMENT and (ROOT / ".env").exists():
            raise RuntimeError("Existing .env found. Run scripts/upgrade_lyra.py --legacy-env .env to prepare an upgrade")
        directory = new_candidate(deployment)
        selected = layout or "all"
        try:
            generate(directory, selected, settings or {}, {name: secrets.token_hex(32) for name in required_credentials(selected)})
            activate(deployment, directory)
        except BaseException:
            shutil.rmtree(directory)
            raise
        return True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--layout", choices=LAYOUTS)
    parser.add_argument("--deployment", type=Path, default=DEPLOYMENT)
    parser.add_argument("--console-domain")
    parser.add_argument("--gateway-domain")
    args = parser.parse_args()
    if bool(args.console_domain) != bool(args.gateway_domain):
        parser.error("Supply both --console-domain and --gateway-domain for generated TLS configuration")
    settings = None
    if args.console_domain:
        settings = {"CONSOLE_DOMAIN": args.console_domain, "GATEWAY_DOMAIN": args.gateway_domain,
                    "CONSOLE_ORIGIN": f"https://{args.console_domain}"}
    if initialize(args.deployment, args.layout, settings):
        print("Created file-based deployment configuration with separate credentials.")
    else:
        print("Preserved the active deployment configuration and credentials.")


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError) as error:
        print(error, file=sys.stderr)
        sys.exit(1)
