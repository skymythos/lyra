#!/usr/bin/env python3
"""Exercise authenticated model discovery against isolated real services."""
from contextlib import ExitStack
from decimal import Decimal
from pathlib import Path
import json
import os
import secrets
import shutil
import subprocess
import tempfile
import urllib.request
import uuid

from test_usage_settlement_e2e import (
    ROOT, PLATFORM, SCHEMA, PG_IMAGE, REDIS_IMAGE, PG_USER, PG_DATABASE,
    MODEL_SLUG, UPSTREAM_MODEL, USAGE_PATH, ManagedServer, ProviderHandler,
    api, check, clean_process_env, container_port, docker, healthy, port,
    process, provision, stop_process, wait_until,
)


def models(gateway, secret):
    request = urllib.request.Request(gateway + "/v1/models", headers={"Authorization": "Bearer " + secret})
    with urllib.request.urlopen(request, timeout=10) as response:
        check(response.status == 200, "model discovery failed")
        body = json.load(response, parse_float=Decimal)
    check(body["object"] == "list", "model list envelope differs")
    return {item["id"]: item for item in body["data"]}


def run_case(public, gateway, fixture, provider_url):
    token = fixture["admin_token"]
    model = api(public, "/api/v1/supply/models", token=token)["items"][0]
    offer = model["offers"][0]
    model_update = {"id": model["id"], "slug": MODEL_SLUG, "display_name": "Usage E2E",
                    "manufacturer": "Fixture Maker", "context_window": 64000,
                    "employee_input_price": "3.123456789123456789", "employee_output_price": "5.25",
                    "employee_cached_input_price": "1.5"}
    def update_offer(weight):
        api(public, "/api/v1/supply/model-offers/upsert", {
            "id": offer["id"], "model_id": model["id"], "provider_id": fixture["provider"]["id"],
            "upstream_model": UPSTREAM_MODEL, "input_price": "1", "output_price": "2",
            "cached_input_price": "0.5", "weight": weight, "protocols": ["openai_chat_completions"],
            "max_input_tokens": 128000, "max_output_tokens": 4096, "enabled": True,
        }, token)
    def current():
        return models(gateway, fixture["secret"])
    def visible():
        return MODEL_SLUG in current()
    wait_until(visible, "initial model discovery")
    old_prices = current()[MODEL_SLUG]["pricing_headline"]
    check(Decimal(str(old_prices["input_usd_per_1m"])) == Decimal("3"),
          "initial retail price differs")
    api(public, "/api/v1/supply/models/upsert", model_update, token)
    wait_until(lambda: Decimal(str(current()[MODEL_SLUG]["pricing_headline"]["input_usd_per_1m"]))
               == Decimal("3.123456789123456789"), "retail price refresh")
    item = current()[MODEL_SLUG]
    check(item["object"] == "model" and item["created"] > 0 and item["owned_by"] == "Fixture Maker", "model identity metadata differs")
    check((item["context_window"], item["max_input_tokens"], item["max_output_tokens"]) == (64000, 128000, 4096), "model limits differ")
    prices = item["pricing_headline"]
    check(Decimal(str(prices["input_usd_per_1m"])) == Decimal("3.123456789123456789") and
          Decimal(str(prices["output_usd_per_1m"])) == Decimal("5.25") and
          Decimal(str(prices["cached_input_usd_per_1m"])) == Decimal("1.5"), "retail pricing differs or lost precision")
    check(item["capabilities"]["chat_completions"] is True and item["capabilities"]["responses"] is False, "initial protocol capabilities differ")
    for field in ("modality_input", "modality_output", "billing_unit", "price_items", "time_zone", "utc_offset", "time_range_prices", "tools"):
        check(field in item, f"missing response field: {field}")
    update_offer(0)
    wait_until(lambda: not visible(), "zero-weight model removal")
    update_offer(1)
    wait_until(visible, "positive-weight model restoration")
    api(public, "/api/v1/supply/providers/upsert", {
        "name": "Second fixture provider", "slug": "second-fixture-provider",
        "base_urls": {"anthropic": provider_url}, "api_key": "fixture-" + secrets.token_hex(16), "enabled": True,
    }, token)
    providers = api(public, "/api/v1/supply/providers", token=token)["items"]
    second = next(p for p in providers if p["slug"] == "second-fixture-provider")
    api(public, "/api/v1/supply/providers/credit", {"provider_id": second["id"], "amount": "1", "idempotency_key": str(uuid.uuid4())}, token)
    second_offer = {
        "model_id": model["id"], "provider_id": second["id"], "upstream_model": "second-upstream",
        "input_price": "1", "output_price": "2", "cached_input_price": "0.5", "weight": 1,
        "protocols": ["anthropic_messages"], "max_input_tokens": 64000, "max_output_tokens": 1024, "enabled": True,
    }
    created_offer = api(public, "/api/v1/supply/model-offers/upsert", second_offer, token)
    wait_until(lambda: current()[MODEL_SLUG]["capabilities"]["anthropic_messages"], "second protocol activation")
    item = current()[MODEL_SLUG]
    check((item["max_input_tokens"], item["max_output_tokens"]) == (64000, 1024),
          "positive-weight offer limits were not aggregated")
    second_offer.update({"id": created_offer["id"], "weight": 0})
    api(public, "/api/v1/supply/model-offers/upsert", second_offer, token)
    wait_until(lambda: not current()[MODEL_SLUG]["capabilities"]["anthropic_messages"], "zero-weight protocol removal")
    item = current()[MODEL_SLUG]
    check(item["capabilities"]["chat_completions"] is True, "positive-weight protocol disappeared")
    check((item["max_input_tokens"], item["max_output_tokens"]) == (128000, 4096),
          "zero-weight offer affected token limits")


def main():
    go_binary = Path(os.environ.get("USAGE_E2E_PLATFORM_BINARY", PLATFORM / "bin/server")).resolve()
    gateway_binary = Path(os.environ.get("USAGE_E2E_GATEWAY_BINARY", ROOT / "target/debug/tclaw-gateway")).resolve()
    check(go_binary.is_file() and gateway_binary.is_file(),
          "build the current Go Platform and Rust Gateway binaries before this test")
    identity = uuid.uuid4().hex[:12]
    pg_name, redis_name = f"models-e2e-pg-{identity}", f"models-e2e-redis-{identity}"
    created = []
    processes = []
    servers = []
    with ExitStack() as stack:
        platform_log = stack.enter_context(tempfile.TemporaryFile(mode="w+"))
        gateway_log = stack.enter_context(tempfile.TemporaryFile(mode="w+"))
        fixture_dir = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="models-e2e-")))
        config_dir = fixture_dir / "configs"
        config_dir.mkdir()
        for name in ("config.yaml", "manufacturers.yaml", "supply_provider_templates.yaml"):
            shutil.copyfile(PLATFORM / "configs" / name, config_dir / name)
        try:
            docker("run", "--rm", "-d", "--name", pg_name,
                   "-e", f"POSTGRES_USER={PG_USER}", "-e", f"POSTGRES_DB={PG_DATABASE}",
                   "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "-p", "127.0.0.1::5432", PG_IMAGE)
            created.append(pg_name)
            docker("run", "--rm", "-d", "--name", redis_name,
                   "-p", "127.0.0.1::6379", REDIS_IMAGE)
            created.append(redis_name)
            pg_port, redis_port = container_port(pg_name, 5432), container_port(redis_name, 6379)
            wait_until(lambda: docker("exec", pg_name, "pg_isready", "-h", "127.0.0.1", "-U", PG_USER, "-d", PG_DATABASE) != "", "PostgreSQL")
            wait_until(lambda: docker("exec", redis_name, "redis-cli", "PING") == "PONG", "Redis")
            docker("exec", "-i", pg_name, "psql", "-U", PG_USER, "-d", PG_DATABASE,
                   "-v", "ON_ERROR_STOP=1", input_bytes=SCHEMA.read_bytes())
            upstream = ManagedServer(ProviderHandler)
            servers.append(upstream)
            public_port, inner_port, gateway_port = port(), port(), port()
            public, inner, gateway = (f"http://127.0.0.1:{p}" for p in (public_port, inner_port, gateway_port))
            callback_token = secrets.token_hex(32)
            platform_env = clean_process_env()
            platform_env.update({
                "HOME": str(fixture_dir),
                "PLATFORM_ENV": "smoke", "PLATFORM_BOOTSTRAP_SECRET_ID": "",
                "PLATFORM_AUTH_JWT_SECRET": secrets.token_hex(32),
                "PLATFORM_AUTH_INTERNAL_API_TOKEN": secrets.token_hex(32),
                "PLATFORM_CONFIG_ENCRYPT_KEY": secrets.token_hex(32),
                "PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN": callback_token,
                "PLATFORM_DATA_DATABASE_PRIMARY_DSN": f"postgres://{PG_USER}@127.0.0.1:{pg_port}/{PG_DATABASE}?sslmode=disable",
                "PLATFORM_DATA_DATABASE_ANALYTICS_DSN": "",
                "PLATFORM_DATA_REDIS_ADDR": f"127.0.0.1:{redis_port}",
                "PLATFORM_DATA_REDIS_PASSWORD": "", "PLATFORM_DATA_REDIS_DB": "0",
                "PLATFORM_DATA_REDIS_TLS": "false",
                "PLATFORM_SERVER_PUBLIC_HTTP_ADDR": f"127.0.0.1:{public_port}",
                "PLATFORM_SERVER_INTERNAL_HTTP_ADDR": f"127.0.0.1:{inner_port}",
                "PLATFORM_DATA_MODEL_CATALOG_BASE_URL": "",
                "PLATFORM_DATA_MODEL_CATALOG_API_KEY": "",
            })
            platform_proc = process(go_binary, fixture_dir, platform_env, platform_log, config_dir)
            processes.append(platform_proc)
            wait_until(lambda: healthy(public), "Platform")
            fixture = provision(public, upstream.url)
            gateway_env = clean_process_env()
            gateway_env.update({
                "HOME": str(fixture_dir),
                "ADDR": f"127.0.0.1:{gateway_port}", "METRICS_ADDR": "",
                "REDIS_ADDR": f"127.0.0.1:{redis_port}", "REDIS_PASSWORD": "", "REDIS_DB": "0",
                "PLATFORM_GATEWAY_TOKEN": callback_token,
                "PLATFORM_USAGE_REPORT_URL": inner + USAGE_PATH,
                "PLATFORM_HYDRATE_URL": inner + "/inner/api/v1/apikey/hydrate",
                "GATEWAY_INSTANCE_ID": "models-e2e-" + identity,
            })
            gateway_proc = process(gateway_binary, fixture_dir, gateway_env, gateway_log)
            processes.append(gateway_proc)
            wait_until(lambda: urllib.request.urlopen(gateway + "/health", timeout=1).status == 200, "Gateway")
            run_case(public, gateway, fixture, upstream.url)
        finally:
            for proc in reversed(processes):
                stop_process(proc)
            for server in reversed(servers):
                server.close()
            cleanup_errors = []
            for name in reversed(created):
                result = subprocess.run(["docker", "rm", "-f", name], stdout=subprocess.DEVNULL,
                                        stderr=subprocess.PIPE, check=False)
                if result.returncode:
                    cleanup_errors.append(name)
            check(not cleanup_errors, f"failed to remove isolated fixture containers: {cleanup_errors}")
    print("PASS: real Gateway/Platform/PostgreSQL/Redis model discovery and weight refresh")


if __name__ == "__main__":
    main()
