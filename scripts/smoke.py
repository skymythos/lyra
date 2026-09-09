#!/usr/bin/env python3
"""Verify listener health, embedded SPA assets and unauthenticated rejection."""

import re
import urllib.error
import urllib.request

from init_env import load_env


def get(url: str, expected: int = 200) -> bytes:
    try:
        response = urllib.request.urlopen(url, timeout=10)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        if response.status != expected:
            raise RuntimeError(f"{url}: expected HTTP {expected}, received {response.status}")
        return response.read()


def main() -> None:
    env = load_env()
    cp = "http://127.0.0.1:" + env.get("CONTROL_PLANE_PORT", "18888")
    gw = "http://127.0.0.1:" + env.get("GATEWAY_PORT", "8080")
    get(cp + "/healthz")
    get(gw + "/health")
    get(gw + "/ready")
    html = get(cp + "/").decode()
    if "<html" not in html.lower():
        raise RuntimeError("Control plane did not serve the embedded console")
    assets = re.findall(r'(?:src|href)="(/assets/[^"?#]+\.(?:js|css))', html)
    if not assets:
        raise RuntimeError("Console HTML did not reference built JavaScript or CSS")
    for asset in sorted(set(assets)):
        if not get(cp + asset):
            raise RuntimeError("Empty console asset: " + asset)
    get(cp + "/api/v1/account/me", 401)
    get(gw + "/v1/models", 401)
    get(gw + "/metrics", 404)
    print(f"Smoke passed: both services healthy, {len(set(assets))} console assets served, authentication enforced.")


if __name__ == "__main__":
    main()
