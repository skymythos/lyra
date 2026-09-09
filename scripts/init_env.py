#!/usr/bin/env python3
"""Create deployment configuration once, without rotating existing secrets."""

import os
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
)


def initialize(path: Path = ROOT / ".env") -> bool:
    values = {
        "COMPOSE_PROJECT_NAME": "ai-gateway",
        "BIND_ADDR": "127.0.0.1",
        "CONTROL_PLANE_PORT": "18888",
        "CONTROL_PLANE_INTERNAL_PORT": "18889",
        "CONTROL_PLANE_WEBHOOK_PORT": "18890",
        "GATEWAY_PORT": "8080",
        "GATEWAY_METRICS_PORT": "9090",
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
    print("Created .env with independent secrets (mode 0600)." if created else "Kept existing .env unchanged.")
