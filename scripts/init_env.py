#!/usr/bin/env python3
"""Create deployment configuration once, without rotating existing secrets."""

import os
import fcntl
from pathlib import Path
import secrets

ROOT = Path(__file__).resolve().parent.parent
SECRET_KEYS = (
    "POSTGRES_PASSWORD",
    "REDIS_PASSWORD",
    "PLATFORM_AUTH_JWT_SECRET",
    "PLATFORM_AUTH_INTERNAL_API_TOKEN",
    "PLATFORM_AUTH_MFA_ENCRYPT_KEY",
    "PLATFORM_CONFIG_ENCRYPT_KEY",
    "PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN",
    "LYRA_ENGINE_TOKEN",
    "LYRA_GATEWAY_TOKEN",
    "LYRA_DELEGATION_KEY",
)

LYRA_UPGRADE_KEYS = (
    "LYRA_ENGINE_TOKEN", "LYRA_GATEWAY_TOKEN", "LYRA_DELEGATION_KEY",
    "LYRA_ENGINE_PORT", "LYRA_INTERNAL_PORT",
)


def upgrade_lyra(path: Path, defaults: dict[str, str]) -> None:
    """Append missing Lyra settings without rotating any existing configuration."""
    if path.is_symlink():
        return
    descriptor = os.open(path, os.O_RDWR | os.O_APPEND | os.O_NOFOLLOW)
    with os.fdopen(descriptor, "r+") as stream:
        fcntl.flock(stream, fcntl.LOCK_EX)
        content = stream.read()
        present = {line.partition("=")[0].strip() for line in content.splitlines()
                   if "=" in line and not line.lstrip().startswith("#")}
        missing = [key for key in LYRA_UPGRADE_KEYS if key not in present]
        if missing:
            stream.write("\n# Lyra service settings; existing values are preserved.\n")
            stream.writelines(f"{key}={defaults[key]}\n" for key in missing)
            stream.flush()
            os.fsync(stream.fileno())


def initialize(path: Path = ROOT / ".env") -> bool:
    values = {
        "COMPOSE_PROJECT_NAME": "ai-gateway",
        "BIND_ADDR": "127.0.0.1",
        "CONTROL_PLANE_PORT": "18888",
        "CONTROL_PLANE_INTERNAL_PORT": "18889",
        "CONTROL_PLANE_WEBHOOK_PORT": "18890",
        "GATEWAY_PORT": "8080",
        "GATEWAY_METRICS_PORT": "9090",
        "LYRA_ENGINE_PORT": "8082",
        "LYRA_INTERNAL_PORT": "8081",
        "POSTGRES_PORT": "15432",
        "REDIS_PORT": "16379",
        "VITE_PORT": "5173",
        "CONSOLE_ORIGIN": "http://localhost:18888",
        "GATEWAY_INSTANCE_ID": "local-gateway-1",
    }
    values.update({key: secrets.token_hex(32) for key in SECRET_KEYS})
    try:
        descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    except FileExistsError:
        upgrade_lyra(path, values)
        return False
    with os.fdopen(descriptor, "w") as stream:
        stream.write("# Generated locally. Preserve this file with your persistent data.\n")
        stream.writelines(f"{key}={value}\n" for key, value in values.items())
    return True


def load_env(path: Path = ROOT / ".env") -> dict[str, str]:
    if not path.is_file():
        raise RuntimeError("Missing .env; run make init first")
    values = {}
    for number, raw in enumerate(path.read_text().splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        key, separator, value = line.partition("=")
        if not separator or not key.replace("_", "").isalnum():
            raise RuntimeError(f"Invalid .env entry at line {number}")
        values[key] = value
    values.update({key: os.environ[key] for key in values if key in os.environ})
    missing = [key for key in SECRET_KEYS if not values.get(key)]
    if missing:
        raise RuntimeError("Missing .env settings: " + ", ".join(missing))
    return values


if __name__ == "__main__":
    created = initialize()
    print("Created .env with independent secrets (mode 0600)." if created else "Preserved existing .env values; added missing Lyra settings if needed.")
