#!/usr/bin/env python3
"""Exercise Gateway usage retries against real Platform, PostgreSQL, and Redis.

The script owns disposable containers, servers, credentials, and ports. The
callback proxy forwards Gateway's original report bytes to Platform; it drops
the first committed acknowledgement and gates the retry acknowledgement.
"""

from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from decimal import Decimal
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import http.client
import json
import os
import secrets
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


ROOT = Path(__file__).resolve().parent.parent
PLATFORM = ROOT / "control-plane"
sys.path.insert(0, str(PLATFORM / "tools"))
from fixture_ports import reserve_port

SCHEMA = PLATFORM / "migrations/001_schema.sql"
PG_IMAGE = os.environ.get("USAGE_E2E_POSTGRES_IMAGE", "postgres:16-alpine")
REDIS_IMAGE = os.environ.get("USAGE_E2E_REDIS_IMAGE", "redis:7-alpine")
PG_USER = "usage_e2e"
PG_DATABASE = "usage_e2e"
UPSTREAM_MODEL = "upstream-model"
MODEL_SLUG = "usage-e2e-model"
USAGE_PATH = "/inner/api/v1/gateway/usage/report"
RESERVE_PATH = "/inner/api/v1/supply/reserve-v2"


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def clean_process_env():
    return {key: os.environ[key] for key in ("PATH", "HOME", "TMPDIR", "SSL_CERT_FILE")
            if key in os.environ}


def docker(*args, input_bytes=None):
    result = subprocess.run(
        ["docker", *args], input=input_bytes, stdout=subprocess.PIPE,
        stderr=subprocess.PIPE, check=False,
    )
    if result.returncode:
        raise RuntimeError(f"isolated Docker fixture command failed: {result.stderr.decode()[-1500:]}")
    return result.stdout.decode().strip()


def container_port(name, internal):
    mapped = docker("port", name, f"{internal}/tcp")
    check(mapped.startswith("127.0.0.1:") and "\n" not in mapped,
          "fixture port must have one loopback mapping")
    return int(mapped.rsplit(":", 1)[1])


def wait_until(action, label, timeout=30):
    deadline = time.monotonic() + timeout
    last_error = None
    while time.monotonic() < deadline:
        try:
            if action():
                return
        except (OSError, AssertionError, RuntimeError, subprocess.CalledProcessError) as error:
            last_error = error
        time.sleep(0.1)
    raise RuntimeError(f"{label} did not become ready") from last_error


def http_json(base, path, payload=None, token=None, request_id=None, timeout=15):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    if request_id:
        headers["X-Request-ID"] = request_id
    body = None if payload is None else json.dumps(payload).encode()
    request = urllib.request.Request(base + path, data=body, headers=headers)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as error:
        try:
            return error.code, json.load(error)
        except ValueError:
            return error.code, {}


def healthy(base):
    with urllib.request.urlopen(base + "/healthz", timeout=1) as response:
        return response.status == 200


def api(base, path, payload=None, token=None):
    status, body = http_json(base, path, payload, token)
    check(status == 200 and body.get("code") == 0,
          f"API {path} returned HTTP {status}, code {body.get('code')}")
    return body["data"]


def sql(container, statement):
    return docker("exec", container, "psql", "-U", PG_USER, "-d", PG_DATABASE,
                  "-At", "-v", "ON_ERROR_STOP=1", "-c", statement)


def sql_request(container, request_id, select):
    valid = str(uuid.UUID(request_id))
    return sql(container, select.replace("{request_id}", valid))


class FixtureHTTPServer(ThreadingHTTPServer):
    allow_reuse_address = False
    allow_reuse_port = False


class ManagedServer:
    def __init__(self, handler):
        self.server = FixtureHTTPServer(("127.0.0.1", 0), handler)
        self.server.daemon_threads = True
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        self.url = f"http://127.0.0.1:{self.server.server_port}"

    def close(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)


class ProviderHandler(BaseHTTPRequestHandler):
    calls = []
    lock = threading.Lock()
    stream_first_frame_event = None
    fail_next = False

    def log_message(self, *_args):
        pass

    def do_POST(self):
        size = int(self.headers.get("Content-Length", "0"))
        payload = json.loads(self.rfile.read(size))
        with self.lock:
            self.calls.append((self.path, payload))
            fail = self.fail_next
            type(self).fail_next = False
        check(self.path == "/v1/chat/completions", "unexpected provider path")
        if fail:
            raw = b'{"error":{"message":"temporarily unavailable"}}'
            self.send_response(503)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
            return
        if payload.get("stream"):
            frames = [
                b'data: {"model":"upstream-model","choices":[{"delta":{"content":"settled"},"finish_reason":null}]}\n\n',
                b'data: {"choices":[{"delta":{},"finish_reason":"stop"}]}\n\n',
                b'data: {"usage":{"prompt_tokens":1000,"completion_tokens":100,"prompt_tokens_details":{"cached_tokens":200}}}\n\n',
                b'data: [DONE]\n\n',
            ]
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("X-Upstream-Request-ID", "mock-" + uuid.uuid4().hex)
            self.send_header("Content-Length", str(sum(map(len, frames))))
            self.end_headers()
            for index, frame in enumerate(frames):
                self.wfile.write(frame)
                self.wfile.flush()
                if index == 0 and self.stream_first_frame_event is not None:
                    check(self.stream_first_frame_event.wait(5),
                          "client did not receive the first stream frame")
            return
        response = {
            "id": "provider-response", "object": "chat.completion", "model": UPSTREAM_MODEL,
            "choices": [{"index": 0, "message": {"role": "assistant", "content": "settled"},
                         "finish_reason": "stop"}],
            "usage": {"prompt_tokens": 1000, "completion_tokens": 100,
                      "prompt_tokens_details": {"cached_tokens": 200}},
        }
        raw = json.dumps(response).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("X-Upstream-Request-ID", "mock-" + uuid.uuid4().hex)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)


class CallbackState:
    def __init__(self, platform_url):
        self.platform_url = platform_url
        self.first_committed = threading.Event()
        self.retry_arrived = threading.Event()
        self.retry_arrived_at = None
        self.release_ack = threading.Event()
        self.lock = threading.Lock()
        self.reports = []
        self.first_ack = None
        self.retry_ack = None
        self.reject_ack = None
        self.mode = "drop_first"
        self.reserve_mode = "forward"
        self.reserves = []
        self.paths = []


class CallbackHandler(BaseHTTPRequestHandler):
    state = None

    def log_message(self, *_args):
        pass

    def do_POST(self):
        state = self.state
        raw = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        with state.lock:
            state.paths.append(self.path)
        if self.path == RESERVE_PATH and state.reserve_mode == "missing":
            self._respond(404, b'{}')
            return
        if self.path == USAGE_PATH:
            with state.lock:
                state.reports.append(raw)
                attempt = len(state.reports)
                mode = state.mode
            if mode in ("reject", "reject_family"):
                invalid = json.loads(raw)
                if mode == "reject":
                    invalid["schema_version"] = 99
                else:
                    detail = invalid["token_detail"]
                    detail["family"] = "openai" if detail["family"] == "anthropic" else "anthropic"
                forwarded = json.dumps(invalid).encode()
            else:
                forwarded = raw
        else:
            attempt = 0
            mode = "forward"
            forwarded = raw
            check(self.path in (RESERVE_PATH, "/inner/api/v1/supply/claim"),
                  "unexpected callback path")
        parsed = urllib.parse.urlparse(state.platform_url)
        connection = http.client.HTTPConnection(parsed.hostname, parsed.port, timeout=15)
        headers = {"Content-Type": "application/json"}
        if self.headers.get("Authorization"):
            headers["Authorization"] = self.headers["Authorization"]
        if self.headers.get("X-Request-ID"):
            headers["X-Request-ID"] = self.headers["X-Request-ID"]
        try:
            connection.request("POST", self.path, body=forwarded, headers=headers)
            response = connection.getresponse()
            result = response.read()
            status = response.status
        finally:
            connection.close()
        if self.path == RESERVE_PATH:
            with state.lock:
                state.reserves.append((json.loads(raw), status, json.loads(result)))
            if state.reserve_mode == "legacy":
                detail = json.loads(result)
                if detail.get("data"):
                    detail["data"].pop("contract_version", None)
                result = json.dumps(detail).encode()
        if self.path == USAGE_PATH and mode in ("reject", "reject_family"):
            state.reject_ack = (status, json.loads(result))
        if self.path == USAGE_PATH and mode == "drop_first" and attempt == 1:
            detail = json.loads(result)
            state.first_ack = (status, detail)
            state.first_committed.set()
            self.close_connection = True
            return
        if self.path == USAGE_PATH and mode == "drop_first" and attempt >= 2:
            if attempt == 2:
                state.retry_ack = (status, json.loads(result))
                state.retry_arrived_at = time.monotonic()
                state.retry_arrived.set()
            check(state.release_ack.wait(timeout=15), "retry acknowledgement was not released")
        self._respond(status, result)

    def _respond(self, status, raw):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        try:
            self.wfile.write(raw)
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True


def fixture_binaries():
    go_binary = Path(os.environ.get("USAGE_E2E_PLATFORM_BINARY", PLATFORM / "bin/server")).resolve()
    gateway_binary = Path(os.environ.get(
        "USAGE_E2E_GATEWAY_BINARY", ROOT / "target/debug/tclaw-gateway"
    )).resolve()
    check(go_binary.is_file() and gateway_binary.is_file(),
          "build the current Go Platform and Rust Gateway binaries before this test")
    return go_binary, gateway_binary


def write_secret(directory, name, value):
    secrets_dir = directory / "secrets"
    secrets_dir.mkdir(mode=0o700, exist_ok=True)
    path = secrets_dir / name
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as file:
        file.write(value + "\n")
    return path.relative_to(directory).as_posix()


def write_config(directory, name, data):
    path = directory / name
    path.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")
    return path


def platform_config(directory, public_port, inner_port, gateway, pg_port, redis_port,
                    callback_token, inner_token=None):
    directory.mkdir(mode=0o700)
    for name in ("manufacturers.yaml", "supply_provider_templates.yaml"):
        shutil.copyfile(PLATFORM / "configs" / name, directory / name)
    return write_config(directory, "control-plane.yaml", {
        "version": 1,
        "environment": "local",
        "server": {
            "public_http": {"addr": f"127.0.0.1:{public_port}"},
            "internal_http": {"addr": f"127.0.0.1:{inner_port}"},
        },
        "auth": {
            "jwt_secret_file": write_secret(directory, "jwt", secrets.token_hex(32)),
            "internal_api_token_file": write_secret(
                directory, "internal-api", inner_token or secrets.token_hex(32)
            ),
        },
        "config_encrypt_key_file": write_secret(directory, "config-encryption", secrets.token_hex(32)),
        "data": {
            "database": {
                "primary_dsn_file": write_secret(
                    directory, "postgres-dsn",
                    f"postgres://{PG_USER}@127.0.0.1:{pg_port}/{PG_DATABASE}?sslmode=disable"
                ),
            },
            "redis": {"addr": f"127.0.0.1:{redis_port}"},
            "gateway_internal": {
                "base_url": gateway,
                "callback_token_file": write_secret(directory, "gateway-callback", callback_token),
            },
        },
    })


def gateway_config(gateway_port, redis_port, inner, instance_prefix, usage_report_url=None):
    config = {
        "version": 1,
        "mode": "ai-gateway",
        "gateway": {"listen": f"127.0.0.1:{gateway_port}", "instance_prefix": instance_prefix},
        "redis": {"addr": f"127.0.0.1:{redis_port}"},
        "control_plane": {
            "base_url": inner,
            "callback_token_file": "secrets/gateway-callback",
        },
        "observability": {"metrics_enabled": False},
    }
    if usage_report_url is not None:
        config["control_plane"]["usage_report_url"] = usage_report_url
    return config


def process(binary, cwd, log, config):
    return subprocess.Popen(
        [str(binary), "--config", str(config)],
        cwd=cwd,
        env={**clean_process_env(), "HOME": str(cwd)},
        stdout=log,
        stderr=log,
    )


def stop_process(proc):
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=10)


def provision(public, provider_url):
    check(api(public, "/api/v1/auth/bootstrap/status")["required"],
          "fixture database is not empty")
    admin = {"email": f"admin-{secrets.token_hex(8)}@example.invalid",
             "password": secrets.token_urlsafe(24) + "aA1!", "name": "Fixture admin"}
    api(public, "/api/v1/auth/bootstrap", admin)
    admin_token = api(public, "/api/v1/auth/login", admin)["access_token"]
    member = {"email": f"member-{secrets.token_hex(8)}@example.invalid",
              "password": secrets.token_urlsafe(24) + "aA1!", "name": "Fixture member"}
    created = api(public, "/api/v1/member/create", member, admin_token)["member"]
    member_token = api(public, "/api/v1/auth/login", member)["access_token"]
    key = api(public, "/api/v1/apikey/personal", token=member_token)["key"]
    secret = api(public, "/api/v1/apikey/reveal", {"key_id": key["id"]}, member_token)["full_secret"]
    limits = {"day_limit_usd": "1.00", "d7_limit_usd": "1.00", "d30_limit_usd": "1.00"}
    api(public, "/api/v1/member/spend_limits", {"user_id": created["user_id"], **limits}, admin_token)
    api(public, "/api/v1/apikey/update_limits", {"key_id": key["id"], "limits": limits}, admin_token)
    api(public, "/api/v1/supply/providers/upsert",
        {"name": "Fixture provider", "slug": "fixture-provider", "base_urls": {"openai": provider_url},
         "api_key": "fixture-" + secrets.token_hex(16), "enabled": True}, admin_token)
    provider = api(public, "/api/v1/supply/providers", token=admin_token)["items"][0]
    api(public, "/api/v1/supply/providers/credit",
        {"provider_id": provider["id"], "amount": "1", "idempotency_key": str(uuid.uuid4())}, admin_token)
    api(public, "/api/v1/supply/models/upsert",
        {"slug": MODEL_SLUG, "display_name": "Usage E2E", "employee_input_price": "3",
         "employee_output_price": "5", "employee_cached_input_price": "1"}, admin_token)
    model = api(public, "/api/v1/supply/models", token=admin_token)["items"][0]
    api(public, "/api/v1/supply/model-offers/upsert",
        {"model_id": model["id"], "provider_id": provider["id"], "upstream_model": UPSTREAM_MODEL,
         "input_price": "1", "output_price": "2", "cached_input_price": "0.5",
         "weight": 1, "protocols": ["openai_chat_completions"], "max_input_tokens": 128000,
         "max_output_tokens": 4096, "enabled": True}, admin_token)
    return {"admin_token": admin_token, "member_token": member_token, "key": key, "model": model,
            "secret": secret, "provider": provider, "member": created}


def budget_buckets_for_request(pg, request_id):
    rows = sql_request(pg, request_id,
        "SELECT b.scope_type, b.period_days, b.spent_amount::text, b.reserved_amount::text "
        "FROM spend_budget_buckets b JOIN spend_budget_allocations a "
        "ON b.scope_type=a.scope_type AND b.scope_id=a.scope_id "
        "AND b.period_days=a.period_days AND b.period_start=a.period_start "
        "JOIN spend_budget_reservations r ON r.id=a.reservation_id "
        "WHERE r.request_id='{request_id}' ORDER BY b.scope_type,b.period_days")
    return [(scope, int(days), Decimal(spent), Decimal(reserved))
            for scope, days, spent, reserved in (line.split("|") for line in rows.splitlines())]


def assert_settlement(pg, request_id, provider_id, key_id, expected_balance, expected_spent):
    check(sql_request(pg, request_id,
        "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}'") == "1",
          "report retries created additional supply reservations")
    row = sql_request(pg, request_id,
        "SELECT count(*), min(cost_usd)::text, bool_and(settled)::text FROM usage_records WHERE request_id='{request_id}'")
    count, cost, settled = row.split("|")
    check((count, Decimal(cost), settled) == ("1", Decimal("0.0031"), "true"),
          "usage record was not settled exactly once at the expected retail cost")
    ledger = sql_request(pg, request_id,
        "SELECT count(*), min(settled_cost)::text FROM supply_ledger WHERE kind='settle' AND reservation_id IN (SELECT id FROM supply_reservations WHERE request_id='{request_id}')")
    count, cost = ledger.split("|")
    check((count, Decimal(cost)) == ("1", Decimal("0.0011")),
          "procurement settlement was duplicated or has an incorrect cost")
    check(Decimal(sql(pg, f"SELECT available_balance::text FROM supply_providers WHERE id={int(provider_id)}")) == Decimal(expected_balance),
          "provider balance is not the single settled amount")
    reservations = sql_request(pg, request_id,
        "SELECT count(*), min(actual_amount)::text, min(status) FROM spend_budget_reservations WHERE request_id='{request_id}'")
    count, amount, status = reservations.split("|")
    check((count, Decimal(amount), status) == ("1", Decimal("0.0031"), "settled"),
          "spend reservation did not settle exactly once")
    allocations = sql_request(pg, request_id,
        "SELECT scope_type, count(*), min(settled_amount)::text FROM spend_budget_allocations WHERE reservation_id IN (SELECT id FROM spend_budget_reservations WHERE request_id='{request_id}') GROUP BY scope_type ORDER BY scope_type")
    check([(part[0], int(part[1]), Decimal(part[2])) for part in (line.split("|") for line in allocations.splitlines())] ==
          [("apikey", 3, Decimal("0.0031")), ("user", 3, Decimal("0.0031"))],
          "member/key budget allocations did not settle exactly")
    check(sql_request(pg, request_id,
        "SELECT count(*) FROM spend_budget_reservations WHERE request_id='{request_id}' AND status='reserved'") == "0",
          "spend budget reservation remains active")
    check(sql_request(pg, request_id,
        "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}' AND status='reserved'") == "0",
          "supply reservation remains active")
    check(sql_request(pg, request_id,
        f"SELECT count(*) FROM usage_records WHERE request_id='{{request_id}}' AND api_key_id={int(key_id)}") == "1",
          "usage record belongs to a different API key")
    buckets = budget_buckets_for_request(pg, request_id)
    check(buckets == [(scope, days, Decimal(expected_spent), Decimal(0))
                      for scope in ("apikey", "user") for days in (1, 7, 30)],
          "member/key budget bucket spend or reservation is incorrect")


def duplicate_raw_report(platform_url, token, raw):
    parsed = urllib.parse.urlparse(platform_url)
    connection = http.client.HTTPConnection(parsed.hostname, parsed.port, timeout=10)
    try:
        connection.request("POST", USAGE_PATH, body=raw,
                           headers={"Content-Type": "application/json", "Authorization": "Bearer " + token})
        response = connection.getresponse()
        body = json.loads(response.read())
        check(response.status == 200 and body.get("recorded") is True,
              f"concurrent replay returned HTTP {response.status}, code {body.get('code')}, error {body.get('error')}")
    finally:
        connection.close()


def gateway_request(gateway_url, secret, request_id, stream=False,
                    first_frame_event=None, terminal_event=None, output_limit=100):
    content = "Answer " * 220
    if stream:
        headers = {"Authorization": "Bearer " + secret, "Content-Type": "application/json",
                   "X-Request-ID": request_id}
        payload = {"model": MODEL_SLUG, "messages": [{"role": "user", "content": content}],
                   "max_tokens": 100, "stream": True}
        request = urllib.request.Request(gateway_url + "/v1/chat/completions",
                                         data=json.dumps(payload).encode(), headers=headers)
        with urllib.request.urlopen(request, timeout=25) as response:
            first = response.readline()
            check(b'"content":"settled"' in first, "stream did not forward an initial content frame")
            if first_frame_event is not None:
                first_frame_event.set()
            frames = [first]
            for frame in response:
                frames.append(frame)
                if terminal_event is not None and frame.startswith(b"data: "):
                    data = frame[6:].strip()
                    if data == b"[DONE]" or (data.startswith(b"{") and any(
                        choice.get("finish_reason") is not None
                        for choice in json.loads(data).get("choices", [])
                    )):
                        terminal_event.arrived_at = time.monotonic()
                        terminal_event.frame = frame
                        terminal_event.set()
            return response.status, b"".join(frames)
    payload = {"model": MODEL_SLUG, "messages": [{"role": "user", "content": content}],
               "stream": False}
    if output_limit is not None:
        payload["max_tokens"] = output_limit
    return http_json(gateway_url, "/v1/chat/completions", payload, secret, request_id, timeout=25)


def run_case(gateway_url, platform_url, pg, fixture, state):
    request_id = str(uuid.uuid4())
    with ThreadPoolExecutor(max_workers=8) as pool:
        future = pool.submit(gateway_request, gateway_url, fixture["secret"], request_id)
        check(state.first_committed.wait(15), "first report did not commit")
        first_status, first_ack = state.first_ack
        check(first_status == 200 and first_ack.get("recorded") is True and first_ack.get("settled") is True,
              f"first Platform settlement failed: HTTP {first_status}, error {first_ack.get('error')}")
        check(first_ack["request_id"] == request_id, "first acknowledgement request ID mismatch")
        check(state.retry_arrived.wait(5), "Gateway did not retry the dropped acknowledgement")
        retry_status, retry_ack = state.retry_ack
        check(retry_status == 200 and retry_ack.get("recorded") is True and retry_ack.get("settled") is True,
              f"real Platform rejected identical retry: HTTP {retry_status}, error {retry_ack.get('error')}")
        check(retry_ack.get("request_id") == request_id, "retry acknowledgement request ID mismatch")
        check(not future.done(), "Gateway returned success before the retry acknowledgement")
        with state.lock:
            reports = state.reports[:]
        check(len(reports) == 2 and reports[0] == reports[1],
              "Gateway retry changed the usage report payload")
        check(not future.done(), "Gateway returned while the acknowledgement was still gated")
        state.release_ack.set()
        status, body = future.result(timeout=15)
    duplicate_raw_report(platform_url, fixture["callback_token"], reports[0])
    with ThreadPoolExecutor(max_workers=5) as replays:
        list(replays.map(lambda _: duplicate_raw_report(platform_url, fixture["callback_token"], reports[0]), range(5)))
    check(status == 200 and body["choices"][0]["message"]["content"] == "settled",
          "Gateway did not return provider success after the real acknowledgement")
    check(len(ProviderHandler.calls) == 1, "Gateway executed the provider more than once")
    assert_settlement(pg, request_id, fixture["provider"]["id"], fixture["key_raw_id"],
                      "0.9989", "0.0031")


def run_rejection_case(gateway_url, pg, fixture, state):
    with state.lock:
        state.mode = "reject"
    rejected_id = str(uuid.uuid4())
    rejected_status, rejected_body = gateway_request(gateway_url, fixture["secret"], rejected_id)
    check(state.reject_ack is not None and state.reject_ack[0] == 400 and
          state.reject_ack[1].get("recorded") is not True,
          "real Platform did not reject the injected invalid schema version")
    check(rejected_status == 502 and rejected_body.get("error", {}).get("code") == "usage_report_failed",
          "Gateway accepted a rejected usage report")
    with state.lock:
        rejected_reports = [json.loads(raw) for raw in state.reports if json.loads(raw).get("request_id") == rejected_id]
    check(len(rejected_reports) == 1, "Gateway retried a deterministic HTTP 400 rejection")
    check(sql_request(pg, rejected_id,
        "SELECT count(*) FROM usage_records WHERE request_id='{request_id}'") == "0",
          "rejected report unexpectedly reached Platform persistence")
    check(sql_request(pg, rejected_id,
        "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}' AND status='reserved'") == "1",
          "unknown supplier cost was incorrectly released after report rejection")
    check(sql_request(pg, rejected_id,
        "SELECT count(*) FROM spend_budget_reservations WHERE request_id='{request_id}' AND status='reserved'") == "1",
          "unknown budget cost was incorrectly released after report rejection")
    check(sql_request(pg, rejected_id,
        "SELECT count(*) FROM supply_ledger WHERE kind='settle' AND reservation_id IN (SELECT id FROM supply_reservations WHERE request_id='{request_id}')") == "0",
          "rejected report produced an unsupported settlement")
    buckets = budget_buckets_for_request(pg, rejected_id)
    check(len(buckets) == 6 and all(spent == Decimal("0.0062") and reserved > 0
                                    for _, _, spent, reserved in buckets),
          "rejected report changed settled spend or lost member/key budget reservations")


def run_stream_case(gateway_url, platform_url, pg, fixture, state):
    request_id = str(uuid.uuid4())
    before = len(ProviderHandler.calls)
    first_frame = threading.Event()
    terminal_seen = threading.Event()
    ProviderHandler.stream_first_frame_event = first_frame
    with ThreadPoolExecutor(max_workers=2) as pool:
        future = pool.submit(gateway_request, gateway_url, fixture["secret"], request_id,
                             True, first_frame, terminal_seen)
        check(first_frame.wait(5), "stream content did not arrive before final settlement")
        check(state.first_committed.wait(15), "stream report did not commit")
        first_status, first_ack = state.first_ack
        check(first_status == 200 and first_ack.get("recorded") is True and first_ack.get("settled") is True,
              f"first stream settlement failed: HTTP {first_status}, error {first_ack.get('error')}")
        check(first_ack.get("request_id") == request_id, "first stream acknowledgement request ID mismatch")
        check(state.retry_arrived.wait(5), "Gateway did not retry stream usage")
        retry_status, retry_ack = state.retry_ack
        check(retry_status == 200 and retry_ack.get("recorded") is True and retry_ack.get("settled") is True,
              f"real Platform rejected identical stream retry: HTTP {retry_status}, error {retry_ack.get('error')}")
        check(retry_ack.get("request_id") == request_id, "stream retry acknowledgement request ID mismatch")
        if terminal_seen.wait(0.2):
            with state.lock:
                attempts = len(state.reports)
            raise AssertionError(
                f"stream success terminal arrived before acknowledgement: frame={terminal_seen.frame!r}, "
                f"retry_at={state.retry_arrived_at}, terminal_at={terminal_seen.arrived_at}, "
                f"attempts={attempts}, gate_open={state.release_ack.is_set()}"
            )
        check(not future.done(), "stream terminal frame was released before acknowledgement")
        with state.lock:
            reports = state.reports[:]
        check(len(reports) == 2 and reports[0] == reports[1],
              "stream retry changed the original Gateway report")
        state.release_ack.set()
        status, body = future.result(timeout=15)
    check(status == 200 and b"data: [DONE]" in body,
          "stream did not release its success terminal after acknowledgement")
    check(terminal_seen.is_set(), "stream client did not observe the success terminal frame")
    check(len(ProviderHandler.calls) == before + 1,
          "Gateway re-executed the provider during stream report retry")
    check(json.loads(reports[0])["token_detail"]["usage"]["completion_tokens"] == 100,
          "separate stream usage frame was lost before reporting")
    assert_settlement(pg, request_id, fixture["provider"]["id"], fixture["key_raw_id"],
                      "0.9978", "0.0062")


def run_reserve_v2_cases(gateway_url, public, pg, fixture, state, provider_url):
    state.mode = "forward"
    request_id = str(uuid.uuid4())
    before = len(ProviderHandler.calls)
    status, body = gateway_request(gateway_url, fixture["secret"], request_id, output_limit=None)
    check(status == 200, f"omitted output request failed: HTTP {status}, {body}")
    check(len(ProviderHandler.calls) == before + 1 and
          ProviderHandler.calls[-1][1].get("max_completion_tokens") == 4096,
          "Gateway did not enforce the first offer's default output limit")
    rows = [row for row in state.reserves if row[0]["request_id"] == request_id]
    check(len(rows) == 1 and rows[0][0]["max_output_tokens"] is None and
          rows[0][0]["candidate_protocols"] == ["openai_chat_completions"] and
          rows[0][2]["data"]["contract_version"] == 2,
          "Gateway did not send an omitted native-only v2 request")

    admin_token = fixture["admin_token"]
    api(public, "/api/v1/supply/providers/upsert",
        {"name": "Retry provider", "slug": "retry-provider", "base_urls": {"openai": provider_url},
         "api_key": "fixture-" + secrets.token_hex(16), "enabled": True}, admin_token)
    provider = next(item for item in api(public, "/api/v1/supply/providers", token=admin_token)["items"]
                    if item["slug"] == "retry-provider")
    api(public, "/api/v1/supply/providers/credit",
        {"provider_id": provider["id"], "amount": "1", "idempotency_key": str(uuid.uuid4())}, admin_token)
    api(public, "/api/v1/supply/model-offers/upsert",
        {"model_id": fixture["model"]["id"], "provider_id": provider["id"], "upstream_model": UPSTREAM_MODEL,
         "input_price": "1", "output_price": "2", "cached_input_price": "0.5",
         "weight": 1, "protocols": ["openai_chat_completions"], "max_input_tokens": 128000,
         "max_output_tokens": 8192, "enabled": True}, admin_token)
    retry_id = str(uuid.uuid4())
    before = len(ProviderHandler.calls)
    ProviderHandler.fail_next = True
    status, body = gateway_request(gateway_url, fixture["secret"], retry_id, output_limit=None)
    rows = [row for row in state.reserves if row[0]["request_id"] == retry_id]
    reserve_statuses = [(row[1], row[2].get("message"), row[2].get("details")) for row in rows]
    check(status == 200, f"native v2 retry failed: HTTP {status}, {body}, reserves={reserve_statuses}")
    check(len(rows) == 2 and all(row[1] == 200 for row in rows),
          "native retry did not make exactly two successful v2 reserves")
    first, child = rows
    check(first[0]["max_output_tokens"] is None and child[0]["max_output_tokens"] is None and
          first[0]["input_bound"] == child[0]["input_bound"] and
          child[0]["previous_reservation_id"] == first[2]["data"]["reservation_id"] and
          child[0]["previous_status"] == 503,
          "retry changed the original request contract")
    first_limit = first[2]["data"]["max_output_tokens"]
    check(first_limit == 4096 and child[2]["data"]["max_output_tokens"] == first_limit and
          len(ProviderHandler.calls) == before + 2 and
          all(call[1].get("max_completion_tokens") == first_limit for call in ProviderHandler.calls[before:]),
          "retry did not freeze the first offer output ceiling")
    check(sql_request(pg, retry_id,
        "SELECT string_agg(status, ',' ORDER BY attempt) FROM supply_reservations WHERE request_id='{request_id}'") == "released,settled",
          "retry did not release the first reservation and settle its replacement")
    check(sql_request(pg, retry_id,
        "SELECT count(*) FROM usage_records WHERE request_id='{request_id}' AND settled") == "1",
          "retried request did not settle exactly one usage record")
    check(sql_request(pg, retry_id,
        "SELECT count(*) FROM spend_budget_reservations WHERE request_id='{request_id}' AND status='settled'") == "1",
          "retry did not reuse the employee budget reservation")
    check(Decimal(sql(pg, f"SELECT available_balance::text FROM supply_providers WHERE id={int(provider['id'])}")) == Decimal("0.9989"),
          "retry provider did not receive exactly one procurement charge")

    for mode in ("missing", "legacy"):
        state.reserve_mode = mode
        before_calls, before_paths = len(ProviderHandler.calls), len(state.paths)
        status, _ = gateway_request(gateway_url, fixture["secret"], str(uuid.uuid4()))
        paths = [path for path in state.paths[before_paths:] if path != USAGE_PATH]
        check(status in (404, 502) and len(ProviderHandler.calls) == before_calls and
              paths == [RESERVE_PATH],
              f"{mode} control plane caused a v1 fallback, claim, or upstream dispatch: HTTP {status}, paths={paths}")
    state.reserve_mode = "forward"


def main(extra_cases=None, run_baseline=True):
    go_binary, gateway_binary = fixture_binaries()
    identity = uuid.uuid4().hex[:12]
    pg_name, redis_name = f"usage-e2e-pg-{identity}", f"usage-e2e-redis-{identity}"
    created = []
    processes = []
    servers = []
    states = []
    with ExitStack() as stack:
        platform_log = stack.enter_context(tempfile.TemporaryFile(mode="w+"))
        gateway_log = stack.enter_context(tempfile.TemporaryFile(mode="w+"))
        fixture_dir = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="usage-e2e-")))
        config_dir = fixture_dir / "configs"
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
            public_port, inner_port, gateway_port = (reserve_port(stack) for _ in range(3))
            public, inner, gateway = (f"http://127.0.0.1:{p}" for p in (public_port, inner_port, gateway_port))
            callback_token = secrets.token_hex(32)
            platform_file = platform_config(
                config_dir, public_port, inner_port, gateway, pg_port, redis_port, callback_token
            )
            platform_proc = process(go_binary, fixture_dir, platform_log, platform_file)
            processes.append(platform_proc)
            wait_until(lambda: healthy(public), "Platform")
            fixture = provision(public, upstream.url)
            fixture["callback_token"] = callback_token
            fixture["key_raw_id"] = int(fixture["key"]["id"].split("_", 1)[1], 36)
            state = CallbackState(inner)
            states.append(state)
            CallbackHandler.state = state
            callback = ManagedServer(CallbackHandler)
            servers.append(callback)
            gateway_file = write_config(config_dir, "gateway.yaml", gateway_config(
                gateway_port, redis_port, inner, "usage-e2e-" + identity, callback.url + USAGE_PATH
            ))
            gateway_proc = process(gateway_binary, fixture_dir, gateway_log, gateway_file)
            processes.append(gateway_proc)
            wait_until(lambda: urllib.request.urlopen(gateway + "/health", timeout=1).status == 200, "Gateway")
            if run_baseline:
                run_case(gateway, inner, pg_name, fixture, state)
                stream_state = CallbackState(inner)
                states.append(stream_state)
                CallbackHandler.state = stream_state
                run_stream_case(gateway, inner, pg_name, fixture, stream_state)
                run_rejection_case(gateway, pg_name, fixture, stream_state)
                run_reserve_v2_cases(gateway, public, pg_name, fixture, stream_state, upstream.url)
            if extra_cases is not None:
                extra_cases(gateway, inner, public, pg_name, fixture)
        finally:
            for state in states:
                state.release_ack.set()
            if ProviderHandler.stream_first_frame_event is not None:
                ProviderHandler.stream_first_frame_event.set()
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
    if run_baseline:
        print("PASS: real Gateway/Platform/PG/Redis lost-ack retries, exact settlement, concurrent duplicates, deterministic rejection, native Reserve v2 defaults/failover/old-server rejection")


if __name__ == "__main__":
    main()
