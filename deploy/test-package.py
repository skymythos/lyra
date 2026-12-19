#!/usr/bin/env python3
"""Exercise a standalone Compose package in a disposable project."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import secrets
import subprocess
import urllib.error
import urllib.request


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def verify_config(config, layout):
    services = config["services"]
    roles = {"gateway", "control-plane"}
    if layout == "split":
        roles.add("lyra-engine")
    require(set(services) == roles | {"prepare-secrets", "postgres", "redis"}, "Unexpected services")
    for name, service in services.items():
        require("build" not in service, f"{name} requires a local build")
        ports = service.get("ports", [])
        require(len(ports) == int(name in {"gateway", "control-plane"}), f"Unexpected ports for {name}")
        for port in ports:
            require(port["host_ip"] == "127.0.0.1", "Non-local port")
        if name in roles:
            require(re.fullmatch(r"ghcr\.io/[a-z0-9._/-]+@sha256:[0-9a-f]{64}", service["image"]),
                    f"Unpinned image for {name}")
    if layout == "split":
        require(services["gateway"]["image"] == services["lyra-engine"]["image"], "Engine version mismatch")


def probe(base, path, expected=200):
    try:
        result = urllib.request.urlopen(base + path, timeout=10)
    except urllib.error.HTTPError as error:
        result = error
    with result:
        require(result.status == expected, f"{path} returned {result.status}")
        return result.read()


def test(directory, config_only):
    project = "lyra-check-" + secrets.token_hex(8)
    prefix = ["docker", "compose", "-p", project, "-f", "compose.yaml"]

    def compose(*args, check=True):
        return subprocess.run(prefix + list(args), cwd=directory, check=check, stdout=subprocess.PIPE, stderr=None if check else subprocess.PIPE, text=True)

    def sql(query):
        return compose("exec", "-T", "postgres", "psql", "-U", "controlplane", "-d", "controlplane",
                       "-v", "ON_ERROR_STOP=1", "-Atc", query).stdout.strip()

    def fingerprint():
        result = compose("exec", "-T", "control-plane", "sh", "-c", "sha256sum /run/secrets/lyra/*")
        return hashlib.sha256(result.stdout.encode()).digest()

    def start():
        compose("up", "-d", "--no-build", "--wait", "--wait-timeout", "180")
        console = "http://" + compose("port", "control-plane", "18888").stdout.strip()
        gateway = "http://" + compose("port", "gateway", "8080").stdout.strip()
        probe(console, "/healthz")
        page = probe(console, "/").decode()
        assets = re.findall(r'(?:src|href)="(/assets/[^"?#]+\.(?:js|css))', page)
        require(assets and all(probe(console, path) for path in assets), "Missing console assets")
        probe(gateway, "/ready")
        probe(gateway, "/v1/models", 401)

    layout = {"lyra-compose": "all", "lyra-compose-split": "split",
              "lyra-compose-gateway-only": "gateway-only"}[directory.name]
    verify_config(json.loads(compose("config", "--format", "json").stdout), layout)
    if config_only:
        return
    try:
        start()
        key = fingerprint()
        sql("CREATE TABLE release_probe AS SELECT 42 AS value")
        compose("down")
        start()
        require(key == fingerprint(), "Credentials changed")
        require(sql("SELECT value FROM release_probe") == "42", "Data lost")
        compose("down")
        subprocess.run(["docker", "volume", "rm", project + "_source-secrets"], check=True)
        attempt = compose("run", "--rm", "--no-deps", "prepare-secrets", check=False)
        require(attempt.returncode != 0 and "Missing source credentials" in attempt.stderr,
                "Expected the bootstrap guard to reject lost credentials")
    finally:
        compose("down", "-v", "--remove-orphans")
    print(f"{layout} verified")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--config-only", action="store_true")
    args = parser.parse_args()
    test(args.directory.resolve(), args.config_only)
