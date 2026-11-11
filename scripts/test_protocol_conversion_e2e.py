#!/usr/bin/env python3
"""Verify non-stream conversions against real Gateway/Platform and owned stores.

Build current binaries, then run this script with USAGE_E2E_PLATFORM_BINARY and
USAGE_E2E_GATEWAY_BINARY if their locations differ from the baseline defaults.
Every credential is generated here. PostgreSQL, Redis, mock servers, and service
processes belong to the disposable harness and are removed even on assertion
failure. No external database, account, or provider is used.
"""

from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from http.server import BaseHTTPRequestHandler
import json
import secrets
import threading
import uuid

import test_usage_settlement_e2e as harness


EDGES = (
    ("responses-messages", "openai_responses", "anthropic_messages", "anthropic"),
    ("responses-chat", "openai_responses", "openai_chat_completions", "openai"),
    ("messages-chat", "anthropic_messages", "openai_chat_completions", "openai"),
)
PURCHASE = Decimal("0.0011")
RETAIL = Decimal("0.0031")
PATHS = {"openai_responses": "/v1/responses", "anthropic_messages": "/v1/messages",
         "openai_chat_completions": "/v1/chat/completions"}


def native_usage(family):
    if family == "anthropic":
        return {"input_tokens": 800, "output_tokens": 100, "cache_read_input_tokens": 200}
    return {"prompt_tokens": 1000, "completion_tokens": 100, "total_tokens": 1100,
            "prompt_tokens_details": {"cached_tokens": 200}}


class NativeProviderState:
    def __init__(self, family, protocol, secret):
        self.family, self.protocol, self.secret = family, protocol, secret
        self.mode = "success"
        self.error_status = 500
        self.identity_mode = "valid"
        self.calls = []
        self.identities = []
        self.errors = []
        self.lock = threading.Lock()


def provider_handler(state):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            try:
                body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))))
                with state.lock:
                    state.calls.append((self.path, body, dict(self.headers)))
                    mode = state.mode
                    error_status, identity_mode = state.error_status, state.identity_mode
                harness.check(self.path == PATHS[state.protocol], "wrong upstream protocol path")
                harness.check(body.get("stream") is False, "conversion dispatched a stream")
                harness.check(isinstance(body.get("messages"), list), "converted messages missing")
                if state.family == "anthropic":
                    harness.check(self.headers.get("x-api-key") == state.secret and
                                  self.headers.get("anthropic-version") == "2023-06-01" and
                                  self.headers.get("Authorization") is None,
                                  "Messages target did not receive native authentication")
                    harness.check(body.get("max_tokens") == 100, "Messages output ceiling changed")
                else:
                    harness.check(self.headers.get("Authorization") == "Bearer " + state.secret and
                                  self.headers.get("x-api-key") is None,
                                  "Chat target did not receive native authentication")
                    harness.check(body.get("max_completion_tokens", body.get("max_tokens")) == 100,
                                  "Chat output ceiling changed")
                usage = native_usage(state.family)
                if state.family == "anthropic":
                    result = {"id": "msg_fixture", "type": "message", "role": "assistant",
                              "model": body["model"], "content": [{"type": "text", "text": "converted"}],
                              "stop_reason": "end_turn", "stop_sequence": None, "usage": usage}
                else:
                    result = {"id": "chatcmpl_fixture", "object": "chat.completion", "created": 1,
                              "model": body["model"], "choices": [{"index": 0,
                              "message": {"role": "assistant", "content": "converted"},
                              "finish_reason": "stop"}], "usage": usage}
                status = 200
                if mode == "conversion_error":
                    if state.family == "anthropic":
                        result["content"] = [{"type": "image", "source": {"type": "unsupported"}}]
                    else:
                        result["choices"][0]["message"]["content"] = {"unsupported": True}
                elif mode in ("upstream_error", "unverified_error"):
                    status, result = error_status, {"error": {"message": "fixture billed failure"}, "usage": usage}
                elif mode == "retry":
                    status, result = 503, {"error": {"message": "fixture retryable failure"}}
                raw = json.dumps(result).encode()
                identity = "provider-" + uuid.uuid4().hex
                with state.lock:
                    state.identities.append(identity)
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                if mode != "missing_identity" and identity_mode != "missing":
                    reported_identity = identity + "x" * 1025 if identity_mode == "oversized" else identity
                    self.send_header("request-id" if state.family == "anthropic" else "x-request-id", reported_identity)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
            except Exception as error:
                with state.lock:
                    state.errors.append(str(error))
                self.close_connection = True
    return Handler


def raw_id(value):
    return int(str(value).split("_", 1)[1], 36) if "_" in str(value) else int(value)


def create_provider(public, fixture, name, family, url, secret):
    token = fixture["admin_token"]
    harness.api(public, "/api/v1/supply/providers/upsert",
                {"name": name, "slug": name, "base_urls": {family: url},
                 "api_key": secret, "enabled": True}, token)
    provider = next(item for item in harness.api(public, "/api/v1/supply/providers", token=token)["items"]
                    if item["slug"] == name)
    harness.api(public, "/api/v1/supply/providers/credit",
                {"provider_id": provider["id"], "amount": "1", "idempotency_key": str(uuid.uuid4())}, token)
    return provider


def create_offer(public, fixture, model, provider, protocol, upstream_model, weight):
    harness.api(public, "/api/v1/supply/model-offers/upsert",
                {"model_id": model["id"], "provider_id": provider["id"], "upstream_model": upstream_model,
                 "input_price": "1", "output_price": "2", "cached_input_price": "0.5",
                 "weight": weight, "protocols": [protocol], "max_input_tokens": 128000,
                 "max_output_tokens": 4096, "enabled": True}, fixture["admin_token"])


def request(gateway, fixture, model, entry, request_id):
    content = "Answer " * 220
    payload = {"model": model, "stream": False}
    if entry == "openai_responses":
        payload.update(input=content, max_output_tokens=100)
    else:
        payload.update(messages=[{"role": "user", "content": content}], max_tokens=100)
    return harness.http_json(gateway, PATHS[entry], payload, fixture["secret"], request_id, timeout=30)


def assert_client_response(code, response, entry):
    expected_type = "response" if entry == "openai_responses" else "message"
    harness.check(code == 200 and response.get("object", response.get("type")) == expected_type,
                  f"client received wrong protocol: HTTP {code} {response}")
    content = response["output"][0]["content"] if entry == "openai_responses" else response["content"]
    harness.check(len(content) == 1 and content[0].get("text") == "converted",
                  "converted client content differs from the upstream text")
    if entry == "anthropic_messages":
        usage = response["usage"]
        harness.check(usage["input_tokens"] == 800 and usage["cache_read_input_tokens"] == 200 and
                      usage["cache_creation_input_tokens"] == 0 and usage["cache_creation"] is None,
                      "Messages client cache token buckets differ from native Chat usage")


def callback_state(inner, mode):
    state = harness.CallbackState(inner)
    state.mode = mode
    state.release_ack.set()
    harness.CallbackHandler.state = state
    return state


def assert_unknown(pg, request_id, expected_spent):
    for table in ("supply_reservations", "spend_budget_reservations"):
        harness.check(harness.sql_request(pg, request_id,
                      f"SELECT count(*) FROM {table} WHERE request_id='{{request_id}}' AND status='unknown'") == "1",
                      f"unverified identity lost {table} unknown hold")
    harness.check(harness.sql_request(pg, request_id,
        "SELECT count(*) FROM usage_records WHERE request_id='{request_id}' AND NOT settled "
        "AND delivery_status='unknown'") == "1", "unverified identity was reported as settled")
    harness.check(harness.sql_request(pg, request_id,
        "SELECT count(*) FROM supply_ledger WHERE kind IN ('release','settle') AND reservation_id IN "
        "(SELECT id FROM supply_reservations WHERE request_id='{request_id}')") == "0",
        "unverified identity refunded or finalized the provider charge")
    buckets = harness.budget_buckets_for_request(pg, request_id)
    harness.check(len(buckets) == 6 and all(spent == expected_spent and reserved > 0
                                          for _, _, spent, reserved in buckets),
                  "unknown report changed settled spend or released budget holds")


def assert_native_settlement(pg, request_id, entry, upstream, family, expected_spent,
                             status, delivery, attempts=1):
    record = json.loads(harness.sql_request(pg, request_id,
        "SELECT row_to_json(t)::text FROM (SELECT family,request_path,provider_usage,input_tokens,output_tokens,"
        "cached_tokens,cost_usd,original_cost_usd,settled,resource_status,delivery_status FROM usage_records "
        "WHERE request_id='{request_id}') t"))
    harness.check(record["family"] == family and record["request_path"] == PATHS[entry] and
                  record["provider_usage"] == native_usage(family), "native usage or entry attribution changed")
    harness.check((record["input_tokens"], record["output_tokens"], record["cached_tokens"]) == (800, 100, 200),
                  "provider usage was parsed using the client protocol")
    harness.check(Decimal(str(record["cost_usd"])) == RETAIL and
                  Decimal(str(record["original_cost_usd"])) == PURCHASE and record["settled"] and
                  record["resource_status"] == status and record["delivery_status"] == delivery,
                  f"native settlement amounts or outcomes differ: {record}")
    harness.check(harness.sql_request(pg, request_id,
        "SELECT count(*) FROM usage_records WHERE request_id='{request_id}'") == "1", "usage duplicated")
    harness.check(harness.sql_request(pg, request_id,
        "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}'") == str(attempts),
        "unexpected reservation attempts")
    route = harness.sql_request(pg, request_id,
        "SELECT entry_protocol,upstream_protocol,protocol FROM supply_reservations "
        "WHERE request_id='{request_id}' AND status='settled'")
    harness.check(route == "|".join((entry, upstream, family)), "frozen dispatch route differs")
    ledger = harness.sql_request(pg, request_id,
        "SELECT count(*),min(settled_cost)::text FROM supply_ledger WHERE kind='settle' AND reservation_id IN "
        "(SELECT id FROM supply_reservations WHERE request_id='{request_id}')").split("|")
    harness.check(ledger[0] == "1" and Decimal(ledger[1]) == PURCHASE,
                  "procurement ledger was not settled once")
    budget = harness.sql_request(pg, request_id,
        "SELECT count(*),min(actual_amount)::text,min(status) FROM spend_budget_reservations "
        "WHERE request_id='{request_id}'").split("|")
    harness.check(budget[0] == "1" and Decimal(budget[1]) == RETAIL and budget[2] == "settled",
                  "employee budget was not settled once")
    harness.check(harness.budget_buckets_for_request(pg, request_id) ==
                  [(scope, days, expected_spent, Decimal(0)) for scope in ("apikey", "user") for days in (1, 7, 30)],
                  "member/key budgets diverged from exact cumulative retail cost")


def run_cases(gateway, inner, public, pg, fixture):
    spent = Decimal(0)
    for name, entry, upstream, family in EDGES:
        secret = "fixture-" + secrets.token_hex(16)
        provider_state = NativeProviderState(family, upstream, secret)
        server = harness.ManagedServer(provider_handler(provider_state))
        fallback_server = None
        native_server = None
        try:
            provider = create_provider(public, fixture, name, family, server.url, secret)
            token = fixture["admin_token"]
            harness.api(public, "/api/v1/supply/models/upsert",
                        {"slug": name, "display_name": name, "employee_input_price": "3",
                         "employee_output_price": "5", "employee_cached_input_price": "1",
                         "exposed_protocols": [entry]}, token)
            model = next(item for item in harness.api(public, "/api/v1/supply/models", token=token)["items"]
                         if item["slug"] == name)
            create_offer(public, fixture, model, provider, upstream, name + "-upstream", 10)
            # Keep a native route below every converted offer and prove that
            # default offer weights outrank native protocol preference.
            # Conversion-only model discovery has its own isolated test.
            native_family = "anthropic" if entry == "anthropic_messages" else "openai"
            native_secret = "fixture-" + secrets.token_hex(16)
            native_state = NativeProviderState(native_family, entry, native_secret)
            native_server = harness.ManagedServer(provider_handler(native_state))
            native_provider = create_provider(public, fixture, name + "-native", native_family,
                                              native_server.url, native_secret)
            create_offer(public, fixture, model, native_provider, entry, name + "-native", 1)
            charged = 0
            cases = [(mode, 500, "valid") for mode in
                     ("success", "conversion_error", "upstream_error", "reject_family", "missing_identity")]
            cases.extend(("unverified_error", status, identity) for status in (500, 429, 503)
                         for identity in ("missing", "oversized"))
            for mode, upstream_status, identity_mode in cases:
                provider_state.mode = "success" if mode == "reject_family" else mode
                provider_state.error_status, provider_state.identity_mode = upstream_status, identity_mode
                case_name = f"{mode}-{upstream_status}-{identity_mode}" if mode == "unverified_error" else mode
                confirmed_status = "http_429" if upstream_status == 429 else "http_5xx"
                state = callback_state(inner, "drop_first" if mode == "success" else
                                       "reject_family" if mode == "reject_family" else "forward")
                request_id = str(uuid.uuid4())
                before = len(provider_state.calls)
                code, response = request(gateway, fixture, name, entry, request_id)
                harness.check(not provider_state.errors, f"mock dispatch mismatch: {provider_state.errors}")
                harness.check(not native_state.calls, "lower-weight native offer outranked conversion")
                harness.check(len(provider_state.calls) == before + 1,
                              f"expected one inference, got {len(provider_state.calls) - before}: HTTP {code} {response}; "
                              f"reserve statuses={[(row[1], row[2].get('message')) for row in state.reserves]}")
                reports = state.reports[:]
                harness.check(reports, "Gateway emitted no native usage report")
                raw = json.loads(reports[0])
                harness.check(raw["token_detail"]["family"] == family and
                              raw["token_detail"]["usage"] == native_usage(family),
                              f"Gateway native usage differs: {raw['token_detail']}; HTTP {code} {response}")
                reserves = state.reserves
                harness.check(len(reserves) == 1 and reserves[0][0]["entry_protocol"] == entry and
                              reserves[0][0]["conversion_contract"] == "text-v1" and
                              reserves[0][2]["data"]["upstream_protocol"] == upstream,
                              "reserve-v2 conversion contract missing")
                if mode == "success":
                    assert_client_response(code, response, entry)
                    harness.check(len(reports) == 2 and reports[0] == reports[1] and state.first_ack[0] == 200,
                                  "lost acknowledgement changed report bytes or repeated settlement")
                elif mode == "reject_family":
                    assert_client_response(code, response, entry)
                    harness.check(state.reject_ack and state.reject_ack[0] == 200 and len(reports) == 1,
                                  f"family mismatch review was not acknowledged: HTTP {code}, ack={state.reject_ack}")
                    assert_unknown(pg, request_id, spent)
                    harness.check(harness.sql_request(pg, request_id,
                        "SELECT count(*) FROM supply_usage_review_facts WHERE reservation_id IN "
                        "(SELECT id FROM supply_reservations WHERE request_id='{request_id}') "
                        "AND reason='supply_usage_family_mismatch' AND resolved_at IS NULL") == "1",
                        "family mismatch native usage was not retained for review")
                    # The original Gateway report has the verified native family.
                    # Replaying it confirms the pending request exactly once.
                    harness.duplicate_raw_report(inner, fixture["callback_token"], reports[0])
                elif mode in ("missing_identity", "unverified_error"):
                    expected_http = upstream_status if mode == "unverified_error" else 502
                    expected_code = "upstream_request_failed" if mode == "unverified_error" else "upstream_request_identity_unavailable"
                    harness.check(code == expected_http and response.get("error", {}).get("code") == expected_code and
                                  raw["status"] == "upstream_error" and raw["delivery_status"] == "unknown" and
                                  not raw.get("upstream_request_id"),
                                  f"untrusted provider identity was not kept unknown: {case_name}, HTTP {code} {response}")
                    before_replay = harness.sql(pg, "SELECT available_balance::text FROM supply_providers "
                                               f"WHERE id={raw_id(provider['id'])}")
                    with ThreadPoolExecutor(max_workers=3) as pool:
                        list(pool.map(lambda _: harness.duplicate_raw_report(inner, fixture["callback_token"], reports[0]), range(3)))
                    assert_unknown(pg, request_id, spent)
                    harness.check(harness.sql(pg, "SELECT available_balance::text FROM supply_providers "
                                  f"WHERE id={raw_id(provider['id'])}") == before_replay,
                                  "unknown report replay changed the supplier hold")
                    harness.check(harness.sql_request(pg, request_id,
                        "SELECT count(*) FROM supply_ledger WHERE kind='unknown' AND reservation_id IN "
                        "(SELECT id FROM supply_reservations WHERE request_id='{request_id}')") == "1",
                        "unknown report replay duplicated the ledger")
                    # The mock's independent provider record supplies the ID for
                    # a trusted reconciliation report; Gateway never fabricates it.
                    confirmation = dict(raw, upstream_request_id=provider_state.identities[-1],
                                        status=confirmed_status if mode == "unverified_error" else "success",
                                        delivery_status="completed")
                    reports = [json.dumps(confirmation).encode()]
                    harness.duplicate_raw_report(inner, fixture["callback_token"], reports[0])
                else:
                    expected = "protocol_conversion_failed" if mode == "conversion_error" else "upstream_request_failed"
                    expected_http = 502 if mode == "conversion_error" else 500
                    harness.check(code == expected_http and response.get("error", {}).get("code") == expected,
                                  f"incorrect client failure: HTTP {code}, {response}")
                with ThreadPoolExecutor(max_workers=3) as pool:
                    list(pool.map(lambda _: harness.duplicate_raw_report(inner, fixture["callback_token"], reports[0]), range(3)))
                charged += 1
                spent += RETAIL
                assert_native_settlement(pg, request_id, entry, upstream, family, spent,
                                         confirmed_status if mode in ("upstream_error", "unverified_error") else "success",
                                         "interrupted" if mode == "conversion_error" else "completed")
                balance = Decimal(harness.sql(pg, "SELECT available_balance::text FROM supply_providers "
                                              f"WHERE id={raw_id(provider['id'])}"))
                harness.check(balance == Decimal(1) - PURCHASE * charged, "provider was charged more than once")
                print(f"PASS: {name} {case_name}, exact native procurement/retail settlement", flush=True)

            fallback_secret = "fixture-" + secrets.token_hex(16)
            fallback_state = NativeProviderState(family, upstream, fallback_secret)
            fallback_server = harness.ManagedServer(provider_handler(fallback_state))
            fallback = create_provider(public, fixture, name + "-retry", family, fallback_server.url, fallback_secret)
            create_offer(public, fixture, model, fallback, upstream, name + "-fallback", 5)
            provider_state.mode = "retry"
            provider_state.identity_mode = "valid"
            state = callback_state(inner, "drop_first")
            request_id = str(uuid.uuid4())
            before = len(provider_state.calls)
            code, response = request(gateway, fixture, name, entry, request_id)
            assert_client_response(code, response, entry)
            harness.check(not provider_state.errors and not fallback_state.errors and
                          not native_state.calls and len(provider_state.calls) == before + 1 and
                          len(fallback_state.calls) == 1,
                          "converted failover repeated or misrouted inference")
            harness.check(len(state.reserves) == 2 and
                          state.reserves[1][0]["previous_reservation_id"] == state.reserves[0][2]["data"]["reservation_id"] and
                          state.reserves[1][0]["previous_status"] == 503 and
                          state.reserves[0][0]["input_bound"] == state.reserves[1][0]["input_bound"] and
                          len(state.reports) == 2 and state.reports[0] == state.reports[1],
                          "failover did not preserve the reservation/report contract")
            spent += RETAIL
            assert_native_settlement(pg, request_id, entry, upstream, family, spent, "success", "completed", 2)
            harness.check(harness.sql_request(pg, request_id,
                "SELECT string_agg(status,',' ORDER BY attempt) FROM supply_reservations WHERE request_id='{request_id}'") ==
                "released,settled", "failover left a first-attempt hold")
            for current, expected in ((provider, Decimal(1) - PURCHASE * charged), (fallback, Decimal(1) - PURCHASE)):
                harness.check(Decimal(harness.sql(pg, "SELECT available_balance::text FROM supply_providers "
                              f"WHERE id={raw_id(current['id'])}")) == expected,
                              "failover charged the rejected provider or duplicated the successful charge")
            print(f"PASS: {name} safe 503 failover and lost acknowledgement, one final charge", flush=True)
        finally:
            if fallback_server is not None:
                fallback_server.close()
            if native_server is not None:
                native_server.close()
            server.close()
    print("PASS: all three non-stream conversions on isolated real Gateway/Platform/PostgreSQL/Redis", flush=True)


if __name__ == "__main__":
    harness.main(extra_cases=run_cases, run_baseline=False)
