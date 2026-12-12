#!/usr/bin/env python3
"""Verify listener health, embedded SPA assets and unauthenticated rejection."""

import re
import urllib.error
import urllib.request

from init_env import active_config, load_yaml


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
    settings = load_yaml(active_config() / "compose" / "settings.yaml")
    host = settings["bind_address"]
    if host in ("0.0.0.0", "::", ""):
        host = "127.0.0.1"
    if ":" in host:
        host = f"[{host}]"
    cp = f"http://{host}:{settings['ports']['CONTROL_PLANE_PORT']}"
    gw = f"http://{host}:{settings['ports']['GATEWAY_PORT']}"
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
