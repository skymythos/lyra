#!/usr/bin/env python3
"""Generate a standalone Docker Compose release directory."""

import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts"))

from dev import compose_files
from init_env import LAYOUTS, compose_settings, configurations, load_yaml, required_credentials, write_config


POSTGRES_IMAGE = "postgres:16-alpine@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93"
REDIS_IMAGE = "redis:7-alpine@sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe"
REPOSITORY_COMPONENT = r"[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*"
IMAGE = re.compile(rf"ghcr\.io/(?:{REPOSITORY_COMPONENT}/)+{REPOSITORY_COMPONENT}@sha256:[a-f0-9]{{64}}")


def release_images(path):
    images = load_yaml(path).get("images")
    if not isinstance(images, dict):
        raise RuntimeError("Expected an images mapping in the release image manifest")
    for key in ("gateway", "controlPlane", "migrations"):
        image = images.get(key)
        if not isinstance(image, str) or not IMAGE.fullmatch(image):
            raise RuntimeError(f"images.{key} must be a GHCR image reference pinned by SHA-256 digest")
    return {
        "GATEWAY_IMAGE": images["gateway"],
        "CONTROL_PLANE_IMAGE": images["controlPlane"],
        "POSTGRES_IMAGE": POSTGRES_IMAGE,
        "REDIS_IMAGE": REDIS_IMAGE,
    }


def bundled_file(name, target):
    return {
        "type": "bind",
        "source": f"./{name}",
        "target": target,
        "read_only": True,
        "bind": {"create_host_path": False},
    }


def render_compose(workspace, layout):
    _, _, bases, overrides = compose_files(workspace)
    services = overrides["services"]
    prepare = services["prepare-secrets"]
    prepare["entrypoint"] = ["/bin/sh", "/usr/local/bin/bootstrap-secrets"]
    prepare["tmpfs"] = ["/source:mode=0700,nosuid,nodev,noexec", "/data"]
    prepare["command"].insert(0, " ".join(sorted(required_credentials(layout))))
    prepare["volumes"] = [
        mount for mount in prepare["volumes"] if not mount.endswith(":/source:ro")
    ] + [
        "source-secrets:/bootstrap",
        "postgres-data:/existing/postgres:ro",
        "redis-data:/existing/redis:ro",
        bundled_file("bootstrap-secrets.sh", "/usr/local/bin/bootstrap-secrets"),
        bundled_file("prepare-secrets.sh", "/usr/local/bin/prepare-secrets"),
    ]
    overrides["volumes"] = {"source-secrets": {}}

    for name in ("gateway", "control-plane", "lyra-engine"):
        if name in services:
            service = services[name]
            source, target, _ = service["volumes"][0].rsplit(":", 2)
            service["volumes"] = [bundled_file(Path(source).name, target)]
            service["labels"] = {"lyra.ai/layout": layout}

    postgres_healthcheck = (
        "pg_isready -h 127.0.0.1 -U controlplane -d controlplane && "
        "PGPASSWORD=$$(cat /run/secrets/lyra/postgres-password) "
        "psql -X -h 127.0.0.1 -U controlplane -d controlplane -tAc "
        "'SELECT 1 FROM public.integration_projects LIMIT 0'"
    )
    services["postgres"].update({
        "volumes": [bundled_file("001_schema.sql", "/docker-entrypoint-initdb.d/001_schema.sql")],
        "healthcheck": {"test": ["CMD-SHELL", postgres_healthcheck]},
    })
    override = workspace / "overrides.yaml"
    write_config(override, overrides)
    command = ["docker", "compose", "--project-name", "lyra-release"]
    for path in (*bases, override):
        command.extend(("-f", str(path)))
    env = {key: value for key, value in os.environ.items() if not key.startswith("COMPOSE_")}
    env["COMPOSE_DISABLE_ENV_FILE"] = "1"
    result = subprocess.run(
        command + ["config", "--no-path-resolution", "--no-interpolate", "--no-normalize", "--format", "json"],
        check=True, stdout=subprocess.PIPE, text=True, env=env, cwd=ROOT,
    )
    compose = json.loads(result.stdout)
    compose.pop("name", None)
    compose.pop("x-logging", None)
    for service in compose["services"].values():
        service.pop("build", None)
    return compose


def package(images_path, output, layout):
    if output.is_symlink() or (output.exists() and (not output.is_dir() or any(output.iterdir()))):
        raise RuntimeError(f"Expected a new or empty output directory: {output}")
    settings = release_images(images_path)
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".lyra-package-", dir=output.parent) as temporary:
        workspace = Path(temporary).resolve()
        staged = workspace / "bundle"
        staged.mkdir()
        staged.chmod(0o755)
        local_config = workspace / "compose"
        local_config.mkdir()
        write_config(local_config / "settings.yaml", compose_settings(settings))
        configs = configurations(layout, settings)
        for name, config in configs.items():
            write_config(local_config / name, config, mode=0o644)
        write_config(staged / "compose.yaml", render_compose(workspace, layout), mode=0o644)
        for name in configs:
            (local_config / name).rename(staged / name)
        for source in (
            "LICENSE",
            "LICENSING.md",
            "deploy/bootstrap-secrets.sh",
            "deploy/prepare-secrets.sh",
            "control-plane/migrations/001_schema.sql",
        ):
            target = staged / Path(source).name
            shutil.copyfile(ROOT / source, target)
            target.chmod(0o644)
        staged.rename(output)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--images", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--layout", choices=LAYOUTS, default="all")
    args = parser.parse_args()
    try:
        package(args.images, args.output, args.layout)
    except (OSError, RuntimeError, ValueError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"{error}\n")


if __name__ == "__main__":
    main()
