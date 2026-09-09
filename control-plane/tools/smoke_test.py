#!/usr/bin/env python3
"""Exercise a disposable local control plane with Compose-backed fixtures.

The verification-code fixture substitutes for email delivery. This test does
not contact a mail provider and must only target the local development stack.
"""

import hashlib
import json
import os
import secrets
import subprocess
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
BASE = os.environ.get("SMOKE_BASE_URL", "http://127.0.0.1:18888").rstrip("/")
if urllib.parse.urlparse(BASE).hostname not in {"127.0.0.1", "localhost", "::1"}:
    raise SystemExit("The smoke test only supports a loopback development service.")


def compose(*args):
    return subprocess.check_output(
        ["docker", "compose", "exec", "-T", *args], cwd=ROOT, text=True
    ).strip()


def request(path, payload=None, token=None):
    headers = {"Content-Type": "application/json", "Idempotency-Key": secrets.token_hex(16)}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(
        BASE + path,
        data=None if payload is None else json.dumps(payload).encode(),
        headers=headers,
    )
    try:
        with urllib.request.urlopen(req, timeout=20) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as error:
        raw = error.read()
        try:
            body = json.loads(raw)
        except ValueError:
            body = {}
        return error.code, body


def success(path, payload=None, token=None):
    status, result = request(path, payload, token)
    assert status == 200 and result.get("code") == 0, (
        path, status, result.get("code"), result.get("error_code"), result.get("message")
    )
    return result["data"]


def register():
    email = "smoke-" + secrets.token_hex(8) + "@example.invalid"
    code = str(secrets.randbelow(900000) + 100000)
    tag = hashlib.sha256(("register\0" + email).encode()).hexdigest()[:32]
    compose("redis", "redis-cli", "SET", "emailcode:{" + tag + "}:code", code, "EX", "60")
    return success("/api/v1/auth/register", {
        "name": "Local smoke fixture", "email": email,
        "password": secrets.token_hex(16) + "aA1!", "code": code,
        "agree_terms": True, "locale": "en-US", "timezone": "UTC",
    })["access_token"]


def main():
    status, _ = request("/healthz")
    assert status == 200
    token = register()
    workspace = success("/api/v1/workspace/list", token=token)["items"][0]
    workspace_id = workspace["id"]
    result = success("/api/v1/apikey/create", {
        "workspace_id": workspace_id, "name": "smoke-key",
        "billing_type": "credit_balance", "limits": {"day_limit_usd": 12.34},
    }, token)
    key = result["key"]
    assert key["day_limit_usd"] == 12.34
    removed_fields = {"rpm_limit", "tpm_limit", "concurrency_limit"}
    assert not removed_fields.intersection(key)
    for field in removed_fields:
        status, body = request("/api/v1/apikey/update_limits", {
            "workspace_id": workspace_id, "key_id": key["id"], "limits": {field: 1},
        }, token)
        assert status < 500 and body.get("code") != 0, field
    for path in [
        "/api/v1/workspace/rate_limits/get", "/api/v1/quota/runtime",
        "/api/v1/capacity_alert/get", "/api/v1/usage/quota_trend",
        "/api/v1/lyra/bootstrap", "/api/v1/lyra/custom/list",
    ]:
        status, _ = request(path, token=token)
        assert status == 404, (path, status)
    numeric_id = str(int(key["id"].split("_", 1)[1], 36))
    cache = compose("redis", "redis-cli", "--raw", "HGETALL", "rl:apikey:" + numeric_id + ":cfg").splitlines()
    fields = set(cache[::2])
    assert fields, "API-key cache was not projected"
    assert not any(any(word in field.lower() for word in ("rpm", "tpm", "concurrency", "lyra", "vohu")) for field in fields)
    other_token = register()
    status, body = request("/api/v1/workspace/get?workspace_id=" + workspace_id, token=other_token)
    assert status < 500 and body.get("code") != 0, "Cross-workspace access was allowed"
    sql = "SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND column_name IN ('rpm_limit','tpm_limit','concurrency_limit');"
    assert compose("postgres", "psql", "-U", "controlplane", "-d", "controlplane", "-Atc", sql) == "0"
    print("Smoke passed: registration fixture, workspace isolation, API-key creation, monetary budget, Redis projection, removed fields/routes/schema.")


if __name__ == "__main__":
    main()
