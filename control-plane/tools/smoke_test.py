#!/usr/bin/env python3
"""Exercise identity and fixed-key isolation on an empty local installation."""

import json
import os
import secrets
import urllib.error
import urllib.parse
import urllib.request

BASE = os.environ.get("SMOKE_BASE_URL", "http://127.0.0.1:18888").rstrip("/")
if urllib.parse.urlparse(BASE).hostname not in {"127.0.0.1", "localhost", "::1"}:
    raise SystemExit("The smoke test only supports a loopback development service.")


def request(path, payload=None, token=None):
    headers = {"Content-Type": "application/json", "Idempotency-Key": secrets.token_hex(16)}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=None if payload is None else json.dumps(payload).encode(), headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=20) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as error:
        try:
            return error.code, json.load(error)
        except ValueError:
            return error.code, {}


def success(path, payload=None, token=None):
    status, body = request(path, payload, token)
    assert status == 200 and body.get("code") == 0, (path, status, body.get("code"), body.get("message"))
    return body["data"]


def credentials(label):
    return {"email": label + "-" + secrets.token_hex(8) + "@example.invalid", "password": secrets.token_urlsafe(24) + "aA1!", "name": label}


def main():
    assert request("/healthz")[0] == 200
    assert success("/api/v1/auth/bootstrap/status")["required"], "Use an empty disposable database"
    admin = credentials("admin")
    success("/api/v1/auth/bootstrap", admin)
    token = success("/api/v1/auth/login", admin)["access_token"]
    assert not success("/api/v1/auth/bootstrap/status")["required"]
    context = success("/api/v1/platform/context", token=token)
    assert context["role"] == "admin" and set(context) == {"user_id", "role", "is_admin"}
    member = credentials("member")
    created = success("/api/v1/member/create", member, token)["member"]
    member_token = success("/api/v1/auth/login", member)["access_token"]
    key = success("/api/v1/apikey/personal", token=member_token)["key"]
    assert key["user_id"] == created["user_id"] and key["can_reveal"]
    assert success("/api/v1/apikey/personal", token=member_token)["key"]["id"] == key["id"]
    admin_key = success("/api/v1/apikey/personal", token=token)["key"]
    for actor, target in ((member_token, admin_key), (token, key)):
        status, body = request("/api/v1/apikey/reveal", {"key_id": target["id"]}, actor)
        assert status < 500 and body.get("code") != 0, "Cross-user key reveal was allowed"
    success("/api/v1/apikey/update_limits", {"key_id": key["id"], "limits": {"day_limit_usd": "12.34"}}, token)
    assert success("/api/v1/apikey/personal", token=member_token)["key"]["day_limit_usd"] == 12.34
    success("/api/v1/member/update", {"user_id": created["user_id"], "access_status": "suspended"}, token)
    assert request("/api/v1/platform/context", token=member_token)[0] in (401, 403)
    for path in ("/api/v1/workspace/list", "/api/v1/workspace/get", "/api/v1/apikey/create", "/api/v1/quota/runtime", "/api/v1/lyra/bootstrap"):
        assert request(path, token=token)[0] == 404, path
    print("Smoke passed: atomic bootstrap, single-instance identity, fixed key, user isolation, budget update and suspension.")


if __name__ == "__main__":
    main()
