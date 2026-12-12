#!/usr/bin/env python3
"""Prepare or apply the additive Lyra schema upgrade to the Compose database."""
import argparse
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
from urllib.parse import urlsplit

from init_env import (
    DEPLOYMENT, DICTIONARIES, LEGACY_SECRETS, PORTS, ROOT, activate, deployment_lock, generate,
    layout_of, load_yaml, new_candidate, required_credentials, write_config, write_missing,
)
SCHEMA = ROOT / "control-plane/migrations/001_schema.sql"
TABLES = ("lyra_models", "lyra_model_versions", "lyra_execution_reports")


def migration_sql(schema: str = None) -> str:
    schema = SCHEMA.read_text() if schema is None else schema
    statements = ["BEGIN;", "SELECT pg_advisory_xact_lock(hashtext('ai-gateway-lyra-schema-v1'));"]
    for name in TABLES:
        found = re.search(r"CREATE TABLE IF NOT EXISTS " + name + r" \([\s\S]*?\n\);", schema)
        if not found:
            raise RuntimeError("canonical Lyra table is missing: " + name)
        statements.append(found.group())
    for name in ("lyra_execution_id", "lyra_parent_request_id"):
        found = re.search(r"(?m)^  " + name + r"\s+([^\n,]+),?$", schema)
        if not found:
            raise RuntimeError("canonical usage association is missing: " + name)
        statements.append("ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS " + name + " " + found.group(1).rstrip(",") + ";")
    indexes = re.findall(r"CREATE INDEX IF NOT EXISTS (?:idx_lyra_[a-z_]+|idx_ur_lyra_execution)\s+[\s\S]*?;", schema)
    if len(indexes) < 3:
        raise RuntimeError("canonical Lyra indexes are incomplete")
    statements.extend(indexes)
    statements.append("COMMIT;")
    return "\n".join(statements) + "\n"


def load_legacy_env(path):
    values = {}
    for number, raw in enumerate(path.read_text().splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        key, separator, value = line.removeprefix("export ").partition("=")
        key = key.strip()
        if not separator or not re.fullmatch(r"[A-Z_][A-Z0-9_]*", key) or key in values:
            raise RuntimeError(f"Invalid or repeated legacy setting at line {number}")
        if "${" in value:
            raise RuntimeError(f"Resolve the legacy interpolation for {key} in the input file")
        value = value.strip()
        if value.startswith(("'", '"')):
            try:
                words = shlex.split(value, comments=True)
            except ValueError:
                raise RuntimeError(f"Unrecognized quoted value for {key}") from None
            if len(words) != 1:
                raise RuntimeError(f"Unrecognized quoted value for {key}")
            value = words[0]
        else:
            value = re.split(r"\s+#", value, maxsplit=1)[0].rstrip()
        if "\x00" in value:
            raise RuntimeError(f"Legacy setting {key} contains a control character")
        values[key] = value
    return values


def boolean(key, value):
    normalized = value.lower()
    if normalized in ("true", "t", "1"):
        return True
    if normalized in ("false", "f", "0"):
        return False
    raise RuntimeError(f"Legacy setting {key} must be true or false")


def typed(key, value, kind):
    if kind is bool:
        return boolean(key, value)
    if kind is int:
        try:
            return int(value)
        except ValueError:
            raise RuntimeError(f"Legacy setting {key} must be an integer") from None
    if kind == "listen" and value.startswith(":"):
        return "0.0.0.0" + value
    return value


GATEWAY = {
    "ADDR": ("gateway.listen", "listen"),
    "METRICS_ADDR": ("observability.metrics_listen", "listen"),
    "REDIS_ADDR": ("redis.addr", str), "REDIS_DB": ("redis.db", int), "REDIS_TLS": ("redis.tls", bool),
    "PLATFORM_USAGE_REPORT_URL": ("control_plane.usage_report_url", str),
    "PLATFORM_HYDRATE_URL": ("control_plane.hydrate_url", str),
    "LYRA_ENGINE_URL": ("remote.engine_url", str), "LYRA_INTERNAL_ADDR": ("remote.callback_listen", "listen"),
    "LYRA_MAX_EXECUTIONS": ("gateway.lyra_max_executions", int),
    "QUOTA_SYNC_INTERVAL": ("gateway.quota_sync_interval", str),
    "QUOTA_ADMISSION_WAIT_TIMEOUT": ("gateway.quota_admission_wait_timeout", str),
    "RATE_LIMIT_WINDOW": ("gateway.rate_limit_window", str),
    "STREAM_IDLE_TIMEOUT": ("gateway.stream_idle_timeout", str),
    "TEXT_STREAM_CONVERSION_ENABLED": ("gateway.text_stream_conversion_enabled", bool),
    "DECISION_ROUTING_ENABLED": ("gateway.decision_routing_enabled", bool),
    "L1_CACHE_TTL": ("gateway.l1_ttl", str), "HYDRATE_COOLDOWN": ("gateway.hydrate_cooldown", str),
    "TRUSTED_XFF_HOPS": ("gateway.trusted_xff_hops", int),
    "TOKEN_METRICS_WORKERS": ("gateway.token_metric_workers", int),
    "TOKEN_METRICS_QUEUE_SIZE": ("gateway.token_metric_queue_size", int),
    "TOKEN_METRICS_MAX_OBSERVATION_BYTES": ("gateway.token_metric_max_observation_bytes", int),
    "SHUTDOWN_TIMEOUT": ("gateway.shutdown_timeout", str),
    "RUST_LOG": ("log.level", str),
    "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": ("observability.otlp.traces_endpoint", str),
}
ENGINE = {
    "ADDR": ("engine.listen", "listen"), "SHUTDOWN_TIMEOUT": ("engine.shutdown_timeout", str),
    "PLATFORM_INTERNAL_URL": ("control_plane.base_url", str),
    "LYRA_EXECUTION_REPORT_URL": ("engine.report_url", str), "LYRA_REPORT_OUTBOX_DIR": ("engine.report_dir", str),
    "GATEWAY_INTERNAL_URL": ("remote.gateway_url", str),
    "LYRA_SESSION_REDIS_ADDR": ("redis.addr", str),
    "LYRA_SESSION_REDIS_DB": ("redis.db", int), "LYRA_SESSION_REDIS_TLS": ("redis.tls", bool),
    "RUST_LOG": ("log.level", str),
}
CONTROL = {
    "PLATFORM_ENV": ("environment", str),
    "PLATFORM_SERVER_PUBLIC_HTTP_ADDR": ("server.public_http.addr", "listen"),
    "PLATFORM_SERVER_PUBLIC_HTTP_TIMEOUT": ("server.public_http.timeout", str),
    "PLATFORM_SERVER_PUBLIC_TRUSTED_PROXY_CIDRS": ("server.public_http.trusted_proxy_cidrs", str),
    "PLATFORM_SERVER_CORS_ALLOWED_ORIGINS": ("server.public_http.cors_allowed_origins", str),
    "PLATFORM_SERVER_INTERNAL_HTTP_ADDR": ("server.internal_http.addr", "listen"),
    "PLATFORM_SERVER_INTERNAL_HTTP_TIMEOUT": ("server.internal_http.timeout", str),
    "PLATFORM_SERVER_INTERNAL_TRUSTED_PROXY_CIDRS": ("server.internal_http.trusted_proxy_cidrs", str),
    "PLATFORM_LOG_STDOUT": ("log.stdout", bool),
    "PLATFORM_SUPPLY_DECISION_PROJECTION_ENABLED": ("data.supply_decision_projection_enabled", bool),
    "PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL": ("data.gateway_internal.base_url", str),
    "PLATFORM_DATA_GATEWAY_RESPONSE_HEADER_TIMEOUT": ("data.gateway_internal.response_header_timeout", str),
    "PLATFORM_DATA_GATEWAY_STREAM_FIRST_EVENT_TIMEOUT": ("data.gateway_internal.stream_first_event_timeout", str),
    "PLATFORM_DATA_GATEWAY_STREAM_IDLE_TIMEOUT": ("data.gateway_internal.stream_idle_timeout", str),
    "PLATFORM_DATA_GATEWAY_MAX_STREAM_DURATION": ("data.gateway_internal.max_stream_duration", str),
    "PLATFORM_DATA_REDIS_ADDR": ("data.redis.addr", str),
    "PLATFORM_DATA_REDIS_DB": ("data.redis.db", int), "PLATFORM_DATA_REDIS_TLS": ("data.redis.tls", bool),
    "PLATFORM_DATA_LLM_GATEWAY_BASE_URL": ("data.llm_gateway.base_url", str),
    "PLATFORM_DATA_MODEL_CATALOG_BASE_URL": ("data.model_catalog.base_url", str),
    "PLATFORM_DATA_MODEL_CATALOG_ASSUME_TEXT_OUTPUT_WHEN_MISSING": ("data.model_catalog.assume_text_output_when_missing", bool),
    "PLATFORM_OIDC_ISSUER": ("oidc.issuer", str), "PLATFORM_OIDC_CLIENT_ID": ("oidc.client_id", str),
    "PLATFORM_OIDC_REDIRECT_URL": ("oidc.redirect_url", str), "PLATFORM_OIDC_ALLOW_HTTP": ("oidc.allow_http", bool),
    "PLATFORM_INTEGRATION_ISSUER": ("integration.issuer", str),
    "PLATFORM_INTEGRATION_INSTALLATION_ID": ("integration.installation_id", str),
    "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": ("observability.otlp.traces_endpoint", str),
}
CONTROL.update({
    "PLATFORM_DATA_PROMETHEUS_" + key.upper(): ("data.prometheus." + key, kind)
    for key, kind in (("base_url", str), ("database", str), ("runtime_database", str), ("instance_database", str),
                      ("timeout_ms", int), ("trend_timeout_ms", int))
})
CONTROL_FILES = {
    "PLATFORM_DATA_DATABASE_ANALYTICS_DSN": ("data.database.analytics_dsn_file", "analytics-dsn"),
    "PLATFORM_DATA_LLM_GATEWAY_API_KEY": ("data.llm_gateway.api_key_file", "llm-gateway-api-key"),
    "PLATFORM_DATA_MODEL_CATALOG_API_KEY": ("data.model_catalog.api_key_file", "model-catalog-api-key"),
    "PLATFORM_OIDC_CLIENT_SECRET": ("oidc.client_secret_file", "oidc-client-secret"),
    "PLATFORM_INTEGRATION_TOKEN": ("integration.token_file", "integration-token"),
}
ROLE_FLAGS = {
    "--addr": "ADDR", "--metrics.addr": "METRICS_ADDR", "--redis.addr": "REDIS_ADDR",
    "--redis.password": "REDIS_PASSWORD", "--redis.db": "REDIS_DB", "--redis.tls": "REDIS_TLS",
    "--platform.gateway-token": "PLATFORM_GATEWAY_TOKEN", "--platform.usage-report-url": "PLATFORM_USAGE_REPORT_URL",
    "--platform.hydrate-url": "PLATFORM_HYDRATE_URL", "--quota.instance-id": "GATEWAY_INSTANCE_ID",
    "--quota.sync-interval": "QUOTA_SYNC_INTERVAL", "--quota.admission-wait-timeout": "QUOTA_ADMISSION_WAIT_TIMEOUT",
    "--ratelimit.window": "RATE_LIMIT_WINDOW", "--stream.idle-timeout": "STREAM_IDLE_TIMEOUT",
    "--protocol.text-stream-conversion-enabled": "TEXT_STREAM_CONVERSION_ENABLED",
    "--decision.routing-enabled": "DECISION_ROUTING_ENABLED", "--cache.l1-ttl": "L1_CACHE_TTL",
    "--platform.hydrate-cooldown": "HYDRATE_COOLDOWN", "--proxy.trusted-xff-hops": "TRUSTED_XFF_HOPS",
    "--token-metrics.workers": "TOKEN_METRICS_WORKERS", "--token-metrics.queue-size": "TOKEN_METRICS_QUEUE_SIZE",
    "--token-metrics.max-observation-bytes": "TOKEN_METRICS_MAX_OBSERVATION_BYTES",
    "--shutdown-timeout": "SHUTDOWN_TIMEOUT",
}
UNUSED = {"PLATFORM_AUTH_MFA_ENCRYPT_KEY", "CONTROL_PLANE_WEBHOOK_PORT"}


def set_path(config, path, value):
    *prefix, key = path.split(".")
    for part in prefix:
        config = config.setdefault(part, {})
    config[key] = value


def map_fields(config, source, paths):
    for key, (path, kind) in paths.items():
        if key not in source:
            continue
        value = source[key]
        if not value:
            if key == "PLATFORM_HYDRATE_URL":
                set_path(config, "control_plane.hydrate_enabled", False)
            elif key == "PLATFORM_SERVER_CORS_ALLOWED_ORIGINS":
                set_path(config, path, "")
            continue
        set_path(config, path, typed(key, value, kind))


def save_file(config, path, directory, target, name, value):
    if not isinstance(value, str) or not value or value.strip() == "***" or value.strip().startswith("enc:v1:"):
        raise RuntimeError(f"Provide the original credential for {path} from the trusted source")
    filename = f"{target}-{name}"
    write_missing(directory / filename, value + "\n")
    prefix = "../secrets" if target == "native" else "/run/secrets/lyra"
    set_path(config, path, prefix + "/" + filename)


def parse_flags(args):
    iterator = iter(args)
    result = {}
    for entry in iterator:
        flag, separator, value = entry.partition("=")
        if flag not in ROLE_FLAGS:
            raise RuntimeError("Unmapped legacy runtime argument in command")
        if not separator:
            value = next(iterator, None)
        if value is None or value.startswith("--"):
            raise RuntimeError(f"Missing a legacy runtime argument value for {flag}")
        name = ROLE_FLAGS[flag]
        if name in result:
            raise RuntimeError(f"Repeated legacy runtime argument for {flag}")
        result[name] = value
    return result


def set_exported_fields(control, data, store, target):
    supported = {
        "llm_gateway": {"base_url", "api_key", "environment"},
        "model_catalog": {"base_url", "api_key", "timeout_ms", "assume_text_output_when_missing"},
        "gateway_internal": {"base_url"},
        "web_security": {"allowed_origins"},
    }
    if data.keys() - supported.keys():
        raise RuntimeError("Unmapped system configuration section in export")
    for section, fields in supported.items():
        value = data.get(section)
        if value is None:
            continue
        if not isinstance(value, dict):
            raise RuntimeError(f"Expected exported system config {section} to contain a mapping")
        if value.keys() - fields:
            raise RuntimeError(f"Unmapped field in exported {section}")
        if section == "web_security":
            if "allowed_origins" in value:
                origins = value["allowed_origins"]
                if not isinstance(origins, list) or not all(isinstance(item, str) for item in origins):
                    raise RuntimeError("Expected web_security.allowed_origins to contain a list of origins")
                set_path(control, "server.public_http.cors_allowed_origins", ",".join(origins))
            continue
        if "base_url" in value:
            set_path(control, f"data.{section}.base_url", value["base_url"])
        if section == "gateway_internal":
            continue
        for field in ("environment", "timeout_ms", "assume_text_output_when_missing"):
            if field in value and value[field] is not None:
                set_path(control, f"data.{section}.{field}", value[field])
        if "api_key" in value:
            save_file(control, f"data.{section}.api_key_file", store, target, section + "-exported-key", value["api_key"])


def normalize_legacy_redis(redis):
    seeds = [value.strip() for value in redis["addr"].split(",")]
    if not any("://" in value for value in seeds):
        return
    addresses, schemes = [], set()
    for seed in seeds:
        try:
            url = urlsplit(seed)
            if (url.scheme not in ("redis", "rediss") or not url.hostname or url.username is not None
                    or url.password is not None or url.path not in ("", "/") or url.query or url.fragment
                    or url.port == 0):
                raise ValueError
        except ValueError:
            raise RuntimeError("Invalid legacy Redis URL. Supply host:port and separate credentials") from None
        addresses.append(url.netloc if url.port else f"{url.netloc}:6379")
        schemes.add(url.scheme)
    if len(schemes) > 1:
        raise RuntimeError("Mixed Redis schemes cannot be converted to a single TLS setting")
    redis["addr"] = ",".join(addresses)
    if "rediss" in schemes:
        redis["tls"] = True


def read_effective_compose(path):
    manifest = load_yaml(path)
    services = manifest.get("services", {})
    roles = {"gateway", "control-plane", "lyra-engine", "postgres", "redis"}
    if "gateway" not in services or "control-plane" not in services:
        raise RuntimeError("The effective Compose config must include gateway and control-plane")
    roles.add("caddy")
    result = {}
    settings = {}
    if project_name := manifest.get("name"):
        settings["COMPOSE_PROJECT_NAME"] = project_name
    images = {"gateway": "GATEWAY_IMAGE", "control-plane": "CONTROL_PLANE_IMAGE",
              "postgres": "POSTGRES_IMAGE", "redis": "REDIS_IMAGE", "caddy": "CADDY_IMAGE"}
    port_names = {"gateway": "GATEWAY_PORT", "control-plane": "CONTROL_PLANE_PORT",
                  "postgres": "POSTGRES_PORT", "redis": "REDIS_PORT"}
    for role in sorted(roles & services.keys()):
        workload = services[role]
        env = workload.get("environment", {})
        if not isinstance(env, dict) or any(value is None for value in env.values()):
            raise RuntimeError(f"Supply fully resolved Compose environment values for {role}")
        result[role] = {key: str(value) if not isinstance(value, bool) else str(value).lower() for key, value in env.items()}
        command = workload.get("command")
        if role == "gateway" and command:
            result[role].update(parse_flags(shlex.split(command) if isinstance(command, str) else command))
        if role in images and (image := workload.get("image")):
            settings[images[role]] = image
        if role in port_names and (ports := workload.get("ports")):
            if len(ports) != 1 or not isinstance(ports[0], dict) or not ports[0].get("published"):
                raise RuntimeError(f"Expected one resolved published port for {role}")
            settings[port_names[role]] = str(ports[0]["published"])
            if role in ("gateway", "control-plane"):
                bind = ports[0].get("host_ip", "0.0.0.0")
                if settings.setdefault("BIND_ADDR", bind) != bind:
                    raise RuntimeError("Legacy gateway and control-plane publish on different host addresses")
        if role == "lyra-engine" and (volumes := workload.get("volumes")):
            matches = [volume for volume in volumes if isinstance(volume, dict) and volume.get("target") == "/var/lib/lyra-engine"]
            if len(matches) != 1 or matches[0].get("source") != "lyra-data":
                raise RuntimeError("Prepare the legacy report volume under the Compose lyra-data name before migrating")
    for key in ("CONSOLE_DOMAIN", "GATEWAY_DOMAIN"):
        if value := result.get("caddy", {}).get(key):
            settings[key] = value
    result.pop("caddy", None)
    return result, settings


def convert_candidate(deployment, values, published, effective, control_overrides):
    mode = effective.get("gateway", {}).get("AI_GATEWAY_MODE", values.get("AI_GATEWAY_MODE", "gateway"))
    if mode not in ("gateway", ""):
        raise RuntimeError("Legacy migration expects the gateway process role")
    layout = "split" if not effective or "lyra-engine" in effective else "gateway-only"
    if values.get("LYRA_ENGINE_URL") == "" and "LYRA_ENGINE_URL" in values and not effective:
        layout = "gateway-only"
    gateway_values = values | published | effective.get("gateway", {})
    engine_values = (values | effective.get("lyra-engine", {})) if effective else values
    control_values = values | effective.get("control-plane", {})
    known = (
        LEGACY_SECRETS.keys() | PORTS.keys() | GATEWAY.keys() | ENGINE.keys() | CONTROL.keys() | CONTROL_FILES.keys() | UNUSED |
        {"COMPOSE_PROJECT_NAME", "BIND_ADDR", "CONSOLE_ORIGIN", "CONSOLE_DOMAIN", "GATEWAY_DOMAIN", "VITE_DEV_PLATFORM_PROXY_TARGET",
         "POSTGRES_IMAGE", "REDIS_IMAGE", "CONTROL_PLANE_IMAGE", "GATEWAY_IMAGE", "CADDY_IMAGE", "AI_GATEWAY_MODE",
         "GATEWAY_INSTANCE_ID", "PLATFORM_GATEWAY_TOKEN", "LYRA_PLATFORM_TOKEN", "LYRA_EXECUTION_REPORT_TOKEN",
         "LYRA_SESSION_REDIS_PASSWORD", "PLATFORM_DATA_REDIS_PASSWORD", "PLATFORM_DATA_DATABASE_PRIMARY_DSN"}
    )
    for name, source in (("legacy environment", values), *effective.items()):
        if name in ("postgres", "redis"):
            continue
        unknown = sorted(key for key in source if key not in known and source[key])
        if unknown:
            raise RuntimeError(f"Unmapped settings in {name}: {', '.join(unknown)}")
    if layout == "split" and gateway_values.get("LYRA_ENGINE_URL") == "":
        raise RuntimeError("Enabled legacy Engine conflicts with an empty gateway engine URL")
    if layout == "gateway-only" and gateway_values.get("LYRA_ENGINE_URL"):
        raise RuntimeError("Legacy gateway selects a remote Engine outside the captured Compose layout")
    credentials = {}
    for key, name in LEGACY_SECRETS.items():
        if name not in required_credentials(layout):
            continue
        candidates = {values.get(key), control_values.get(key), gateway_values.get(key), engine_values.get(key)}
        if key == "POSTGRES_PASSWORD":
            candidates.add(effective.get("postgres", {}).get(key))
        if key == "REDIS_PASSWORD":
            candidates.update((control_values.get("PLATFORM_DATA_REDIS_PASSWORD"), engine_values.get("LYRA_SESSION_REDIS_PASSWORD")))
        if key == "PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN":
            candidates.update((gateway_values.get("PLATFORM_GATEWAY_TOKEN"), engine_values.get("LYRA_EXECUTION_REPORT_TOKEN")))
        if key == "PLATFORM_AUTH_INTERNAL_API_TOKEN":
            candidates.add(engine_values.get("LYRA_PLATFORM_TOKEN"))
        candidates.discard(None)
        candidates.discard("")
        if len(candidates) != 1:
            raise RuntimeError(f"Missing or conflicting effective credential for {key}")
        credentials[name] = candidates.pop()
    if gateway_values.get("GATEWAY_INSTANCE_ID"):
        values["GATEWAY_INSTANCE_ID"] = gateway_values["GATEWAY_INSTANCE_ID"]

    def customize(target, files, store):
        gateway, control = files["gateway.yaml"], files["control-plane.yaml"]
        if target == "compose":
            map_fields(gateway, gateway_values, GATEWAY)
            map_fields(control, control_values, CONTROL)
        else:
            map_fields(gateway, values | published, {key: path for key, path in GATEWAY.items() if key not in {
                "ADDR", "METRICS_ADDR", "REDIS_ADDR", "LYRA_ENGINE_URL", "LYRA_INTERNAL_ADDR", "PLATFORM_USAGE_REPORT_URL",
                "PLATFORM_HYDRATE_URL",
            }})
            map_fields(control, values, {key: path for key, path in CONTROL.items() if key not in {
                "PLATFORM_ENV", "PLATFORM_SERVER_PUBLIC_HTTP_ADDR", "PLATFORM_SERVER_INTERNAL_HTTP_ADDR",
                "PLATFORM_SERVER_CORS_ALLOWED_ORIGINS", "PLATFORM_DATA_REDIS_ADDR", "PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL",
            }})
        if target == "compose" and (dsn := control_values.get("PLATFORM_DATA_DATABASE_PRIMARY_DSN")):
            save_file(control, "data.database.primary_dsn_file", store, target, "primary-dsn", dsn)
        for key, (path, name) in CONTROL_FILES.items():
            if control_values.get(key):
                save_file(control, path, store, target, name, control_values[key])
        set_exported_fields(control, control_overrides, store, target)
        if layout == "split":
            if target == "compose":
                map_fields(files["engine.yaml"], engine_values, ENGINE)
            else:
                map_fields(files["engine.yaml"], values, {key: ENGINE[key] for key in (
                    "SHUTDOWN_TIMEOUT", "LYRA_REPORT_OUTBOX_DIR", "LYRA_SESSION_REDIS_DB", "LYRA_SESSION_REDIS_TLS", "RUST_LOG",
                )})
        normalize_legacy_redis(gateway["redis"])
        normalize_legacy_redis(control["data"]["redis"])
        if layout == "split":
            normalize_legacy_redis(files["engine.yaml"]["redis"])
        if target == "compose":
            usage_url = gateway.get("control_plane", {}).get("usage_report_url")
            if usage_url:
                parsed = urlsplit(usage_url)
                gateway["control_plane"]["base_url"] = f"{parsed.scheme}://{parsed.netloc}"

    candidate = new_candidate(deployment)
    try:
        generate(candidate, layout, values, credentials, customize=customize)
    except BaseException:
        shutil.rmtree(candidate)
        raise
    return candidate, layout


def rebased(config, candidate):
    return {key: (rebased(value, candidate) if isinstance(value, dict) else
                  str(candidate / "secrets" / value.removeprefix("/run/secrets/lyra/"))
                  if key.endswith("_file") and isinstance(value, str) and value.startswith("/run/secrets/lyra/") else value)
            for key, value in config.items()}


def check_wiring(candidate, target):
    from dev import listen_port

    folder = candidate / target
    gateway = load_yaml(folder / "gateway.yaml")
    control = load_yaml(folder / "control-plane.yaml")
    layout = layout_of(gateway)
    engine = load_yaml(folder / "engine.yaml") if layout == "split" else gateway
    source = candidate / "secrets"

    def credential(reference):
        if not isinstance(reference, str):
            raise RuntimeError(f"Missing credential reference in {target}")
        path = Path(reference)
        if target == "compose" and path.parent == Path("/run/secrets/lyra"):
            path = source / path.name
        elif not path.is_absolute():
            path = folder / path
        try:
            return path.read_bytes().strip()
        except OSError:
            raise RuntimeError(f"Unreadable candidate credential in {target}") from None

    pairs = [(gateway["control_plane"]["callback_token_file"], control["data"]["gateway_internal"]["callback_token_file"])]
    if layout != "gateway-only":
        pairs.extend((
            (engine["engine"]["report_token_file"], control["data"]["gateway_internal"]["callback_token_file"]),
            (engine["engine"]["catalog_token_file"], control["auth"]["internal_api_token_file"]),
        ))
    if layout == "split":
        pairs.extend((gateway["remote"][key], engine["remote"][key]) for key in ("engine_token_file", "gateway_token_file"))
    if any(credential(left) != credential(right) for left, right in pairs):
        raise RuntimeError(f"Credential references for communicating roles do not match in {target}")

    def check_address(address, listener, hosts):
        url = urlsplit(address)
        if url.hostname in hosts and (url.port or (443 if url.scheme == "https" else 80)) != listen_port(listener):
            raise RuntimeError(f"Service URL disagrees with a configured listener port in {target}")

    inner = control["server"]["internal_http"]["addr"]
    plane_hosts = ("control-plane",) if target == "compose" else ("127.0.0.1", "localhost")
    gateway_hosts = ("gateway",) if target == "compose" else ("127.0.0.1", "localhost")
    check_address(gateway["control_plane"]["base_url"], inner, plane_hosts)
    check_address(control["data"]["gateway_internal"]["base_url"], gateway["gateway"]["listen"], gateway_hosts)
    if layout == "split":
        check_address(engine["control_plane"]["base_url"], inner, plane_hosts)
        engine_hosts = ("lyra-engine",) if target == "compose" else gateway_hosts
        check_address(gateway["remote"]["engine_url"], engine["engine"]["listen"], engine_hosts)
        check_address(engine["remote"]["gateway_url"], gateway["remote"]["callback_listen"], gateway_hosts)
    if target == "compose" and layout != "gateway-only":
        report_dir = Path(engine["engine"]["report_dir"])
        if not report_dir.is_relative_to("/var/lib/lyra-engine") or ".." in report_dir.parts:
            raise RuntimeError("The Compose report directory must be under the mounted lyra-data volume")


def check_candidate(candidate, gateway_binary, control_binary):
    with tempfile.TemporaryDirectory() as temp:
        local = Path(temp)
        for name in DICTIONARIES:
            shutil.copyfile(candidate / "native" / name, local / name)
        for target in ("native", "compose"):
            check_wiring(candidate, target)
            for name, binary in (("control-plane.yaml", control_binary), ("gateway.yaml", gateway_binary), ("engine.yaml", gateway_binary)):
                source = candidate / target / name
                if not source.is_file():
                    continue
                config = source
                if target == "compose":
                    config = local / name
                    write_config(config, rebased(load_yaml(source), candidate))
                try:
                    result = subprocess.run([str(binary.resolve()), "--config", str(config), "--check-config"],
                                            capture_output=True, check=False, timeout=30)
                except (OSError, subprocess.TimeoutExpired):
                    raise RuntimeError(f"Could not run the candidate configuration check for {target}/{name}") from None
                if result.returncode:
                    raise RuntimeError(f"Candidate binary rejected {target}/{name}; inspect the configuration with --check-config")


def main():
    parser = argparse.ArgumentParser(description="Prepare a Lyra schema upgrade or migrate explicit legacy deployment files.")
    parser.add_argument("--apply", action="store_true", help="apply the additive schema to Compose PostgreSQL")
    parser.add_argument("--legacy-env", type=Path, help="explicit legacy .env input")
    parser.add_argument("--legacy-compose-config", type=Path, help="effective standalone Docker Compose config with materialized settings")
    parser.add_argument("--gateway-args-file", type=Path, help="shell-quoted gateway arguments captured in a private file")
    parser.add_argument("--system-config", type=Path, help="mapping of effective overlapping control-plane fields")
    parser.add_argument("--confirm-no-system-overrides", action="store_true")
    parser.add_argument("--deployment", type=Path, default=DEPLOYMENT)
    parser.add_argument("--gateway-binary", type=Path, default=ROOT / "target/debug/tclaw-gateway")
    parser.add_argument("--control-plane-binary", type=Path, default=ROOT / "control-plane/bin/server")
    parser.add_argument("--activate-candidate", type=Path, help="rerun candidate checks and select the prepared configuration")
    args = parser.parse_args()
    if args.legacy_env or args.legacy_compose_config or args.activate_candidate:
        if args.apply:
            parser.error("Choose configuration migration or schema application")
        with deployment_lock(args.deployment):
            if args.activate_candidate is not None:
                check_candidate(args.activate_candidate.resolve(), args.gateway_binary, args.control_plane_binary)
                activate(args.deployment, args.activate_candidate)
                print("Activated the checked deployment files.")
                return
            if not args.system_config and not args.confirm_no_system_overrides:
                parser.error("Supply the effective --system-config or confirm that there are no overrides")
            values = load_legacy_env(args.legacy_env) if args.legacy_env else {}
            effective, compose_settings = read_effective_compose(args.legacy_compose_config) if args.legacy_compose_config else ({}, {})
            values.update(compose_settings)
            try:
                published = parse_flags(shlex.split(args.gateway_args_file.read_text())) if args.gateway_args_file else {}
            except ValueError:
                raise RuntimeError("Invalid legacy runtime argument file") from None
            overlap = load_yaml(args.system_config) if args.system_config else {}
            candidate, layout = convert_candidate(args.deployment, values, published, effective, overlap)
            print(f"Prepared {layout} configuration at {candidate}", flush=True)
            control = load_yaml(candidate / "compose/control-plane.yaml")
            gateway = load_yaml(candidate / "compose/gateway.yaml")
            print(f"Deployment roles: {gateway['mode']}, {control['environment']} control plane")
            print("Control listeners: " + ", ".join(item["addr"] for item in control["server"].values()))
            print(f"Gateway listener: {gateway['gateway']['listen']}")
            print("Credential values were retained in private files. The source configuration is unchanged.")
            check_candidate(candidate, args.gateway_binary, args.control_plane_binary)
            print("Candidate configuration checks passed. To select this version, use --activate-candidate with the candidate directory.")
        return
    sql = migration_sql()
    if not args.apply:
        print(sql, end="")
        return
    subprocess.run([sys.executable, str(ROOT / "scripts/dev.py"), "compose", "--deployment", str(args.deployment),
                    "exec", "-T", "postgres", "psql", "-U", "controlplane", "-d", "controlplane", "-v", "ON_ERROR_STOP=1"],
                   input=sql, text=True, check=True)
    print("Lyra additive schema upgrade complete; existing records and settings retained.")


if __name__ == "__main__":
    try:
        main()
    except (OSError, KeyError, ValueError, RuntimeError) as error:
        print(error, file=sys.stderr)
        sys.exit(1)
