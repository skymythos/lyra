#!/usr/bin/env python3
"""Run native development processes and clean up only their process groups."""

import os
from pathlib import Path
import shutil
import signal
import socket
import subprocess
import sys
import time

from init_env import ROOT, load_env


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


def runtime_env(values: dict[str, str]) -> dict[str, str]:
    env = os.environ.copy()
    env.update(values)
    cp_port = values.get("CONTROL_PLANE_PORT", "18888")
    inner_port = values.get("CONTROL_PLANE_INTERNAL_PORT", "18889")
    gw_port = values.get("GATEWAY_PORT", "8080")
    redis_addr = "127.0.0.1:" + values.get("REDIS_PORT", "16379")
    lyra_port = values.get("LYRA_ENGINE_PORT", "8082")
    lyra_internal_port = values.get("LYRA_INTERNAL_PORT", "8081")
    env.update({
        "PLATFORM_ENV": "local",
        "PLATFORM_BOOTSTRAP_SECRET_ID": "",
        "PLATFORM_DATA_DATABASE_PRIMARY_DSN": "postgres://controlplane:" + values["POSTGRES_PASSWORD"] + "@127.0.0.1:" + values.get("POSTGRES_PORT", "15432") + "/controlplane?sslmode=disable",
        "PLATFORM_DATA_DATABASE_ANALYTICS_DSN": "",
        "PLATFORM_DATA_REDIS_ADDR": redis_addr,
        "PLATFORM_DATA_REDIS_PASSWORD": values["REDIS_PASSWORD"],
        "PLATFORM_DATA_REDIS_DB": "0",
        "PLATFORM_DATA_REDIS_TLS": "false",
        "PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL": f"http://127.0.0.1:{gw_port}",
        "PLATFORM_SERVER_PUBLIC_HTTP_ADDR": f"127.0.0.1:{cp_port}",
        "PLATFORM_SERVER_INTERNAL_HTTP_ADDR": f"127.0.0.1:{inner_port}",
        "PLATFORM_SERVER_STRIPE_WEBHOOK_HTTP_ADDR": "127.0.0.1:" + values.get("CONTROL_PLANE_WEBHOOK_PORT", "18890"),
        "PLATFORM_SERVER_CORS_ALLOWED_ORIGINS": "http://localhost:" + values.get("VITE_PORT", "5173") + ",http://127.0.0.1:" + values.get("VITE_PORT", "5173"),
        "ADDR": f"127.0.0.1:{gw_port}",
        "METRICS_ADDR": "127.0.0.1:" + values.get("GATEWAY_METRICS_PORT", "9090"),
        "REDIS_ADDR": redis_addr,
        "REDIS_DB": "0",
        "REDIS_TLS": "false",
        "PLATFORM_GATEWAY_TOKEN": values["PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN"],
        "PLATFORM_USAGE_REPORT_URL": f"http://127.0.0.1:{inner_port}/inner/api/v1/gateway/usage/report",
        "PLATFORM_HYDRATE_URL": f"http://127.0.0.1:{inner_port}/inner/api/v1/apikey/hydrate",
        "AI_GATEWAY_MODE": "gateway",
        "LYRA_INTERNAL_ADDR": f"127.0.0.1:{lyra_internal_port}",
        "LYRA_ENGINE_URL": f"http://127.0.0.1:{lyra_port}",
        "GATEWAY_INTERNAL_URL": f"http://127.0.0.1:{lyra_internal_port}",
        "PLATFORM_INTERNAL_URL": f"http://127.0.0.1:{inner_port}",
        "LYRA_PLATFORM_TOKEN": values["PLATFORM_AUTH_INTERNAL_API_TOKEN"],
        "LYRA_EXECUTION_REPORT_TOKEN": values["PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN"],
        "LYRA_SESSION_REDIS_ADDR": redis_addr,
        "LYRA_SESSION_REDIS_PASSWORD": values["REDIS_PASSWORD"],
        "LYRA_SESSION_REDIS_DB": "0",
        "LYRA_SESSION_REDIS_TLS": "false",
        "LYRA_REPORT_OUTBOX_DIR": str(ROOT / ".local/lyra-report-outbox"),
        # Prometheus backend for the console health pages; empty keeps monitoring disabled.
        "PLATFORM_DATA_PROMETHEUS_BASE_URL": os.environ.get(
            "PLATFORM_DATA_PROMETHEUS_BASE_URL",
            values.get("PLATFORM_DATA_PROMETHEUS_BASE_URL", ""),
        ),
        "VITE_DEV_PLATFORM_PROXY_TARGET": f"http://127.0.0.1:{cp_port}",
    })
    return env


def component_env(name: str, env: dict[str, str], values: dict[str, str]) -> dict[str, str]:
    if name != "lyra-engine":
        return env
    # The Engine can relay grants but must never receive the signing key.
    allowed = {
        "PATH", "HOME", "TMPDIR", "SSL_CERT_FILE", "GATEWAY_INTERNAL_URL",
        "PLATFORM_INTERNAL_URL", "LYRA_GATEWAY_TOKEN", "LYRA_ENGINE_TOKEN",
        "LYRA_PLATFORM_TOKEN", "LYRA_EXECUTION_REPORT_TOKEN",
        "LYRA_SESSION_REDIS_ADDR", "LYRA_SESSION_REDIS_PASSWORD",
        "LYRA_SESSION_REDIS_DB", "LYRA_SESSION_REDIS_TLS", "LYRA_REPORT_OUTBOX_DIR",
    }
    result = {key: value for key, value in env.items() if key in allowed}
    result.update(AI_GATEWAY_MODE="engine", ADDR="127.0.0.1:" + values.get("LYRA_ENGINE_PORT", "8082"))
    return result


def run(component: str) -> int:
    values = load_env()
    env = runtime_env(values)
    specs = {
        "control-plane": ([str(ROOT / "control-plane/bin/server"), "-conf", "configs"], ROOT / "control-plane", ["CONTROL_PLANE_PORT", "CONTROL_PLANE_INTERNAL_PORT", "CONTROL_PLANE_WEBHOOK_PORT"]),
        "gateway": ([str(ROOT / "target/debug/tclaw-gateway")], ROOT, ["GATEWAY_PORT", "GATEWAY_METRICS_PORT", "LYRA_INTERNAL_PORT"]),
        "lyra-engine": ([str(ROOT / "target/debug/tclaw-gateway")], ROOT, ["LYRA_ENGINE_PORT"]),
        "console": (["npm", "run", "dev", "--", "--host", "127.0.0.1", "--port", values["VITE_PORT"], "--strictPort"], ROOT / "control-plane/console", ["VITE_PORT"]),
    }
    names = ["control-plane", "lyra-engine", "gateway", "console"] if component == "all" else [component]
    for name in names:
        for key in specs[name][2]:
            with socket.socket() as sock:
                try:
                    sock.bind(("127.0.0.1", int(values[key])))
                except OSError as error:
                    raise RuntimeError(f"Port {values[key]} is busy; stop its owner or change {key} in .env") from error
    (ROOT / ".local").mkdir(exist_ok=True)
    children = []

    def interrupted(_signum, _frame):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, interrupted)
    try:
        for name in names:
            command, cwd, _ = specs[name]
            children.append(subprocess.Popen(command, cwd=cwd, env=component_env(name, env, values), start_new_session=True))
            print(f"Started {name}", flush=True)
        print(f"Console: http://127.0.0.1:{values['VITE_PORT']} | Control plane: http://127.0.0.1:{values['CONTROL_PLANE_PORT']} | Gateway: http://127.0.0.1:{values['GATEWAY_PORT']}", flush=True)
        while all(child.poll() is None for child in children):
            time.sleep(0.25)
        raise RuntimeError("A development process exited; shutting down the remaining processes")
    except KeyboardInterrupt:
        return 0
    finally:
        for child in children:
            try:
                os.killpg(child.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
        deadline = time.monotonic() + 15
        for child in children:
            try:
                child.wait(timeout=max(0.1, deadline - time.monotonic()))
            except subprocess.TimeoutExpired:
                os.killpg(child.pid, signal.SIGKILL)
                child.wait()


if __name__ == "__main__":
    try:
        action = sys.argv[1] if len(sys.argv) > 1 else "all"
        if action == "doctor":
            doctor()
        elif action in {"all", "control-plane", "gateway", "lyra-engine", "console"}:
            sys.exit(run(action))
        else:
            raise RuntimeError("Expected doctor, all, control-plane, gateway, lyra-engine or console")
    except (RuntimeError, subprocess.CalledProcessError, OSError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
