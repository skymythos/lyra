#!/usr/bin/env python3
"""Run native development processes and clean up only their process groups."""

import argparse
from contextlib import suppress
import hashlib
import json
import os
import re
from pathlib import Path
import shutil
import signal
import tempfile
import socket
import subprocess
import sys
import time

from init_env import DEPLOYMENT, ROOT, active_config, deployment_lock, layout_of, load_yaml


def doctor() -> None:
    commands = [
        ["go", "version"], ["rustc", "--version"], ["cargo", "--version"],
        ["node", "--version"], ["npm", "--version"], ["cc", "--version"], ["cmake", "--version"],
        ["docker", "compose", "version"],
        ["docker", "version", "--format", "{{.Server.Version}}"],
    ]
    for command in commands:
        if not shutil.which(command[0]):
            raise RuntimeError(f"Missing tool: {command[0]}")
        result = subprocess.run(command, cwd=ROOT, check=True, text=True, capture_output=True)
        print(f"{command[0]}: {result.stdout.splitlines()[0]}", flush=True)
        if command[0] == "node" and int(result.stdout.strip().lstrip("v").split(".")[0]) < 24:
            raise RuntimeError("Node.js 24 or newer is required")
    print("Tool checks passed. The legacy usage outbox migration tool requires libclang and a C++20 toolchain.")


def listen_port(address):
    if not isinstance(address, str) or ":" not in address:
        raise RuntimeError("A deployment listener must specify host and port")
    try:
        port = int(address.rsplit(":", 1)[1])
    except ValueError:
        raise RuntimeError("A deployment listener has a nonnumeric port") from None
    if not 1 <= port <= 65535:
        raise RuntimeError("A deployment listener port is out of range")
    return port


def credential_names(config):
    names = []
    for key, value in config.items():
        if isinstance(value, dict):
            names.extend(credential_names(value))
        elif key.endswith("_file"):
            path = Path(value)
            if path.parent != Path("/run/secrets/lyra") or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", path.name):
                raise RuntimeError(f"Compose credential reference {key} must target /run/secrets/lyra/<file>")
            names.append(path.name)
    return sorted(set(names))


def healthcheck(service, port):
    if service == "control-plane":
        return ["CMD", "wget", "-q", "-O", "/dev/null", f"http://127.0.0.1:{port}/healthz"]
    return ["CMD", "curl", "--fail", "--silent", f"http://127.0.0.1:{port}/ready"]


def compose_files(directory, tls=False, dev_deps=False):
    compose = directory / "compose"
    settings = load_yaml(compose / "settings.yaml")
    gateway_file = compose / "gateway.yaml"
    gateway = load_yaml(gateway_file)
    layout = layout_of(gateway)
    control_file = compose / "control-plane.yaml"
    control = load_yaml(control_file)
    paths = [ROOT / "deploy" / "compose.yaml"]
    if layout != "gateway-only":
        paths.append(ROOT / "deploy" / f"compose.{layout}.yaml")
    if tls:
        paths.append(ROOT / "deploy" / "compose.tls.yaml")
    engine_file = compose / "engine.yaml"
    roles = {"gateway": (gateway_file, gateway, gateway["gateway"]["listen"]),
             "control-plane": (control_file, control, control["server"]["public_http"]["addr"])}
    secrets_mounts = [
        f"{directory / 'secrets'}:/source:ro",
        "control-plane-secrets:/ready/control-plane",
        "gateway-secrets:/ready/gateway",
    ]
    if layout == "split":
        engine = load_yaml(engine_file)
        if engine.get("mode") not in ("lyra-engine", "engine"):
            raise RuntimeError("Split layout requires engine.yaml with mode lyra-engine")
        roles["lyra-engine"] = (engine_file, engine, engine["engine"]["listen"])
        secrets_mounts.append("engine-secrets:/ready/engine")
    if layout != "gateway-only":
        secrets_mounts.append("lyra-data:/ready/reports")
    bound = settings["bind_address"]
    host_ports = settings["ports"]
    options = {"services": {
        "prepare-secrets": {"command": [layout], "volumes": secrets_mounts},
    }}
    for name, (path, config, address) in roles.items():
        port = listen_port(address)
        options["services"]["prepare-secrets"]["command"].append(",".join(credential_names(config)))
        service = {"volumes": [f"{path}:/etc/lyra/{path.name}:ro"],
                   "healthcheck": {"test": healthcheck(name, port)},
                   "labels": {"lyra.ai/config-revision": hashlib.sha256(path.read_bytes()).hexdigest(),
                              "lyra.ai/secret-revision": str(settings.get("secret_revision", "")),
                              "lyra.ai/layout": layout}}
        if name != "lyra-engine":
            published_port = "GATEWAY_PORT" if name == "gateway" else "CONTROL_PLANE_PORT"
            service["ports"] = [f"{bound}:{host_ports[published_port]}:{port}"]
        options["services"][name] = service
    if dev_deps:
        for name, setting, port in (("postgres", "POSTGRES_PORT", 5432), ("redis", "REDIS_PORT", 6379)):
            options["services"][name] = {"ports": [f"127.0.0.1:{host_ports[setting]}:{port}"]}
    if tls:
        caddy = compose / "Caddyfile"
        if not caddy.is_file():
            raise RuntimeError(f"Missing TLS configuration at {caddy}")
        options["services"]["caddy"] = {"volumes": [f"{caddy}:/etc/caddy/Caddyfile:ro"]}
    for name, image in settings.get("images", {}).items():
        if name == "caddy" and not tls:
            continue
        options["services"].setdefault(name, {})["image"] = image
        if name == "gateway" and layout == "split":
            options["services"]["lyra-engine"]["image"] = image
        if name == "redis":
            options["services"]["prepare-secrets"]["image"] = image
    return settings["project_name"], layout, paths, options


def stop_previous_writer(project, layout):
    containers = subprocess.check_output(
        ["docker", "ps", "-q", "--filter", f"label=com.docker.compose.project={project}",
         "--filter", "label=com.docker.compose.service"], text=True,
    ).split()
    if not containers:
        return
    labels = json.loads(subprocess.check_output(["docker", "inspect", *containers], text=True))
    report_owner = {"all": "gateway", "split": "lyra-engine"}.get(layout)
    for item in labels:
        container = item["Config"]["Labels"]
        service = container["com.docker.compose.service"]
        old_layout = container.get("lyra.ai/layout", "split")
        old_writer = service == {"all": "gateway", "split": "lyra-engine"}.get(old_layout)
        if old_writer and service != report_owner:
            subprocess.run(["docker", "stop", "--time", "60", item["Id"]], check=True)


def compose(args):
    parser = argparse.ArgumentParser(prog="dev.py compose")
    parser.add_argument("--tls", action="store_true")
    parser.add_argument("--dev-deps", action="store_true")
    parser.add_argument("--deployment", type=Path, default=DEPLOYMENT)
    parser.add_argument("command", nargs=argparse.REMAINDER)
    options = parser.parse_args(args)
    if not options.command:
        raise RuntimeError("Expected a Docker Compose command")

    def execute():
        project, layout, paths, override = compose_files(
            active_config(options.deployment), options.tls, options.dev_deps,
        )
        with tempfile.TemporaryDirectory() as directory:
            generated = Path(directory) / "deployment.json"
            generated.write_text(json.dumps(override, indent=2))
            command = ["docker", "compose", "--project-name", project]
            for path in [*paths, generated]:
                command.extend(("-f", str(path)))
            if options.command[0] == "up" and not (
                "postgres" in options.command[1:] or "redis" in options.command[1:]
            ):
                stop_previous_writer(project, layout)
                if "--remove-orphans" not in options.command:
                    options.command.insert(1, "--remove-orphans")
            env = {key: value for key, value in os.environ.items() if not key.startswith("COMPOSE_")}
            env["COMPOSE_DISABLE_ENV_FILE"] = "1"
            return subprocess.run([*command, *options.command], cwd=ROOT, env=env).returncode

    if options.command[0] == "up":
        with deployment_lock(options.deployment):
            return execute()
    return execute()


def native_specs(component, directory):
    native = directory / "native"
    gateway = load_yaml(native / "gateway.yaml")
    layout = layout_of(gateway)
    control = load_yaml(native / "control-plane.yaml")
    engine_path = native / "engine.yaml"
    gateway_binary = str(ROOT / "target/debug/tclaw-gateway")
    console_file = native / "console.dev.json"
    console = json.loads(console_file.read_text())
    control_ports = [listen_port(control["server"][name]["addr"]) for name in ("public_http", "internal_http")]
    gateway_ports = [listen_port(gateway["gateway"]["listen"])]
    observability = gateway.get("observability", {})
    if observability.get("metrics_enabled", True):
        gateway_ports.append(listen_port(observability.get("metrics_listen", "127.0.0.1:9090")))
    specs = {
        "control-plane": ([str(ROOT / "control-plane/bin/server"), "--config", str(native / "control-plane.yaml")],
                          ROOT / "control-plane", control_ports, None),
        "gateway": ([gateway_binary, "--config", str(native / "gateway.yaml")], ROOT, gateway_ports, None),
        "console": (["npm", "run", "dev", "--", "--host", "127.0.0.1", "--strictPort"],
                    ROOT / "control-plane/console", [int(console.get("port", 5173))], None),
    }
    if layout == "split":
        engine = load_yaml(engine_path)
        if engine.get("mode") not in ("lyra-engine", "engine"):
            raise RuntimeError("Split layout requires engine.yaml with mode lyra-engine")
        gateway_ports.append(listen_port(gateway["remote"]["callback_listen"]))
        specs["lyra-engine"] = ([gateway_binary, "--config", str(engine_path)], ROOT,
                                [listen_port(engine["engine"]["listen"])], None)
    if component == "all":
        return specs
    if component not in specs:
        raise RuntimeError("The selected gateway.yaml does not use a separate Engine")
    return {component: specs[component]}


def run(component):
    directory = active_config()
    specs = native_specs(component, directory)
    reserved = set()
    for name, (_command, _cwd, ports, _env) in specs.items():
        for port in ports:
            if port in reserved:
                raise RuntimeError(f"Port {port} is configured for multiple local listeners")
            reserved.add(port)
            with socket.socket() as sock:
                try:
                    sock.bind(("127.0.0.1", port))
                except OSError as error:
                    raise RuntimeError(f"Port {port} is busy for {name}; check {directory / 'native'}") from error
    children = []

    def interrupted(_signum, _frame):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, interrupted)
    try:
        for name, (command, cwd, ports, env) in specs.items():
            children.append(subprocess.Popen(command, cwd=cwd, env=env, start_new_session=True))
            print(f"Started {name} on port {ports[0]}", flush=True)
        while all(child.poll() is None for child in children):
            time.sleep(0.25)
        raise RuntimeError("A development process exited; shutting down the remaining processes")
    except KeyboardInterrupt:
        return 0
    finally:
        for child in children:
            with suppress(ProcessLookupError):
                os.killpg(child.pid, signal.SIGTERM)
        deadline = time.monotonic() + 60
        for child in children:
            try:
                child.wait(timeout=max(0.1, deadline - time.monotonic()))
            except subprocess.TimeoutExpired:
                with suppress(ProcessLookupError):
                    os.killpg(child.pid, signal.SIGKILL)
                child.wait()


if __name__ == "__main__":
    try:
        action = sys.argv[1] if len(sys.argv) > 1 else "all"
        if action == "doctor":
            doctor()
        elif action == "compose":
            sys.exit(compose(sys.argv[2:]))
        elif action in {"all", "control-plane", "gateway", "lyra-engine", "console"}:
            sys.exit(run(action))
        else:
            raise RuntimeError("Expected doctor, compose, all, control-plane, gateway, lyra-engine or console")
    except (KeyError, ValueError, RuntimeError, subprocess.CalledProcessError, OSError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
