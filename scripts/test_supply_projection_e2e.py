#!/usr/bin/env python3
"""Verify conversion-only discovery, authorization and dispatch on owned stores.

Uses the disposable Gateway/Platform/PostgreSQL/Redis fixture and native mock
providers from the conversion settlement harness. No external provider is used.
"""

from decimal import Decimal
import json
import secrets
import uuid

import test_protocol_conversion_e2e as conversion

harness = conversion.harness


def catalog(gateway, fixture):
    code, body = harness.http_json(gateway, "/v1/models", token=fixture["secret"])
    harness.check(code == 200 and body.get("catalog_version") == "ai-gateway.v1",
                  f"versioned discovery failed: HTTP {code} {body}")
    return {item["id"]: item for item in body["data"]}


def wait_visibility(gateway, fixture, model, visible):
    harness.wait_until(lambda: (model in catalog(gateway, fixture)) == visible,
                       f"model {model} visibility={visible}")


def upsert_offer(public, fixture, offer, **changes):
    fields = ("id", "model_id", "provider_id", "upstream_model", "input_price", "output_price",
              "cached_input_price", "weight", "protocols", "max_input_tokens", "max_output_tokens", "enabled")
    payload = {key: offer[key] for key in fields if key in offer}
    payload.update(changes)
    harness.api(public, "/api/v1/supply/model-offers/upsert", payload, fixture["admin_token"])


def assert_rejected(gateway, fixture, model, entry, provider_state, pg):
    before = len(provider_state.calls)
    request_id = str(uuid.uuid4())
    code, body = conversion.request(gateway, fixture, model, entry, request_id)
    harness.check(400 <= code < 600 and len(provider_state.calls) == before,
                  f"hidden/unauthorized route was not rejected before inference: HTTP {code} {body}")
    harness.check(harness.sql_request(pg, request_id,
                  "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}'") == "0",
                  "hidden/unauthorized route created a reservation")
    harness.check(harness.sql_request(pg, request_id,
                  "SELECT count(*) FROM usage_records WHERE request_id='{request_id}' AND cost_usd > 0") == "0",
                  "hidden/unauthorized route incurred a charge")
    if code == 502 and body.get("error", {}).get("code") == "usage_report_failed":
        state = harness.CallbackHandler.state
        reports = [json.loads(raw) for raw in state.reports]
        report = next(item for item in reports if item["request_id"] == request_id)
        ack = harness.http_json(state.platform_url, harness.USAGE_PATH, report, fixture["callback_token"])
        raise AssertionError(f"policy rejection was masked by report failure: {ack}; "
                             f"status={report['status']}, model={report.get('model')}, "
                             f"route_trace={report.get('route_trace')}")
    harness.check(code == 400 and body.get("error", {}).get("code") in
                  ("model_not_available", "model_not_allowed"),
                  f"incorrect unavailable/unauthorized response: HTTP {code} {body}")


def run_cases(gateway, inner, public, pg, fixture):
    spent = Decimal(0)
    token = fixture["admin_token"]
    for name, entry, upstream, family in conversion.EDGES:
        slug = "discovery-" + name
        secret = "fixture-" + secrets.token_hex(16)
        provider_state = conversion.NativeProviderState(family, upstream, secret)
        server = harness.ManagedServer(conversion.provider_handler(provider_state))
        try:
            provider = conversion.create_provider(public, fixture, slug, family, server.url, secret)
            harness.api(public, "/api/v1/supply/models/upsert",
                        {"slug": slug, "display_name": slug, "employee_input_price": "3",
                         "employee_output_price": "5", "employee_cached_input_price": "1",
                         "exposed_protocols": [entry]}, token)
            model = next(item for item in harness.api(public, "/api/v1/supply/models", token=token)["items"]
                         if item["slug"] == slug)
            conversion.create_offer(public, fixture, model, provider, upstream, slug + "-upstream", 1)
            model = next(item for item in harness.api(public, "/api/v1/supply/models", token=token)["items"]
                         if item["slug"] == slug)
            offer = model["offers"][0]
            harness.check(len(model["offers"]) == 1 and offer["protocols"] == [upstream],
                          "fixture accidentally includes native entry support")
            wait_visibility(gateway, fixture, slug, True)
            item = catalog(gateway, fixture)[slug]
            capability = "responses" if entry == "openai_responses" else "anthropic_messages"
            harness.check(item["capabilities"].get(capability) is True and
                          item.get("max_input_tokens") == 128000 and item.get("max_output_tokens") == 4096,
                          f"conversion-only capability/limits missing: {item}")
            other = "anthropic_messages" if capability == "responses" else "responses"
            harness.check(not item["capabilities"].get(other) and
                          not item["capabilities"].get("chat_completions"),
                          "unexposed native protocols leaked to discovery")
            state = conversion.callback_state(inner, "forward")
            request_id = str(uuid.uuid4())
            code, body = conversion.request(gateway, fixture, slug, entry, request_id)
            conversion.assert_client_response(code, body, entry)
            spent += conversion.RETAIL
            conversion.assert_native_settlement(pg, request_id, entry, upstream, family,
                                                 spent, "success", "completed")
            harness.check(len(provider_state.calls) == 1 and not provider_state.errors and
                          len(state.reports) == 1, "conversion-only dispatch or usage was duplicated")

            upsert_offer(public, fixture, offer, weight=0)
            wait_visibility(gateway, fixture, slug, False)
            assert_rejected(gateway, fixture, slug, entry, provider_state, pg)
            upsert_offer(public, fixture, offer)
            wait_visibility(gateway, fixture, slug, True)

            upsert_offer(public, fixture, offer, enabled=False)
            wait_visibility(gateway, fixture, slug, False)
            assert_rejected(gateway, fixture, slug, entry, provider_state, pg)
            upsert_offer(public, fixture, offer)
            wait_visibility(gateway, fixture, slug, True)

            for enabled in (False, True):
                harness.api(public, "/api/v1/supply/providers/upsert",
                            {"id": provider["id"], "name": slug, "slug": slug,
                             "base_urls": {family: server.url}, "enabled": enabled}, token)
                wait_visibility(gateway, fixture, slug, enabled)
                if not enabled:
                    assert_rejected(gateway, fixture, slug, entry, provider_state, pg)

            # Seed authorization directly in the owned database: routing-policy
            # creation validates a separate catalog absent from this fixture.
            harness.sql(pg, "INSERT INTO routing_rules(id,name,allowed_models) VALUES "
                        f"(99,'projection-restricted','[\"{harness.MODEL_SLUG}\"]'); "
                        "INSERT INTO routing_policy_bindings(id,policy_id,api_key_id) VALUES "
                        f"(99,99,{int(fixture['key_raw_id'])})")
            upsert_offer(public, fixture, offer)
            wait_visibility(gateway, fixture, slug, False)
            assert_rejected(gateway, fixture, slug, entry, provider_state, pg)
            harness.sql(pg, "DELETE FROM routing_policy_bindings WHERE id=99; DELETE FROM routing_rules WHERE id=99")
            upsert_offer(public, fixture, offer)
            wait_visibility(gateway, fixture, slug, True)
            print(f"PASS: {slug} conversion-only discovery, usage, weight/offer/provider filtering and authorization", flush=True)
        finally:
            server.close()
    print("PASS: all three conversion-only entries on real Gateway/Platform/PostgreSQL/Redis with native mocks", flush=True)


if __name__ == "__main__":
    harness.main(extra_cases=run_cases, run_baseline=False)
