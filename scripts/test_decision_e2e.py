#!/usr/bin/env python3
"""Run Decisions against isolated Gateway, Platform, PostgreSQL and Redis.

Build current binaries first. The shared usage harness owns and removes every
container, server and process; no external provider or account is contacted.
"""

from decimal import Decimal
from http.server import BaseHTTPRequestHandler
import json
import os
import secrets
import threading
import uuid

import test_usage_settlement_e2e as harness


PATHS = {"openai_decisions": "/v1/decisions", "typesafe_systemone": "/v1/systemone"}
CASES = (("openai_decisions", "openai_decisions"),
         ("typesafe_systemone", "typesafe_systemone"),
         ("openai_decisions", "typesafe_systemone"),
         ("typesafe_systemone", "openai_decisions"))


def native_usage(upstream, converted):
    if upstream == "typesafe_systemone":
        return {"input_tokens": 10, "output_tokens": 2}
    cached, write, reasoning = (0, 0, 0) if converted else (2, 3, 1)
    return {"input_tokens": 10, "input_tokens_details": {"cached_tokens": cached,
            "cache_write_tokens": write}, "output_tokens": 2,
            "output_tokens_details": {"reasoning_tokens": reasoning}, "total_tokens": 12}


def prices(upstream, converted):
    if upstream == "openai_decisions" and not converted:
        return Decimal("0.000015"), Decimal("0.000024")
    return Decimal("0.000010"), Decimal("0.000020")


class ProviderState:
    def __init__(self, upstream, entry, secret):
        self.upstream, self.entry, self.secret = upstream, entry, secret
        self.mode = "success"
        self.calls = []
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
                    state.calls.append((self.path, body))
                    mode = state.mode
                harness.check(self.path == PATHS[state.upstream], "wrong decision upstream path")
                harness.check(self.headers.get("Authorization") == "Bearer " + state.secret,
                              "decision supplier credential changed")
                harness.check(body.get("model") == "upstream-" + state.upstream,
                              "decision upstream model changed")
                harness.check("questions" in body and "stream" not in body,
                              "decision request was not prepared as non-stream")
                usage = native_usage(state.upstream, state.entry != state.upstream)
                if state.upstream == "openai_decisions":
                    response = {"model": body["model"], "answers": [{"type": "predicate", "name": "urgent", "probability": 0.9}], "usage": usage}
                else:
                    response = {"model": body["model"], "answers": {"urgent": {"type": "noul", "noul": 0.9}}, "usage": usage}
                if mode == "invalid_usage":
                    response["usage"]["prompt_tokens" if state.upstream == "openai_decisions" else "other_tokens"] = 1
                if mode == "retry":
                    response = {"error": {"message": "temporary supplier failure"}}
                raw = json.dumps(response).encode()
                self.send_response(503 if mode == "retry" else 200)
                self.send_header("Content-Type", "application/json")
                if mode != "missing_id":
                    self.send_header("x-request-id" if state.upstream == "openai_decisions" else "request-id",
                                     "provider-" + uuid.uuid4().hex)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
            except Exception as error:
                with state.lock:
                    state.errors.append(str(error))
                self.close_connection = True
    return Handler


def create_supplier(public, fixture, name, upstream, server, secret, model, weight):
    token = fixture["admin_token"]
    family = "openai" if upstream == "openai_decisions" else "typesafe"
    provider_slug = name.replace("_", "-")
    harness.api(public, "/api/v1/supply/providers/upsert",
                {"name": name, "slug": provider_slug, "base_urls": {family: server.url},
                 "api_key": secret, "enabled": True}, token)
    provider = next(item for item in harness.api(public, "/api/v1/supply/providers", token=token)["items"]
                    if item["slug"] == provider_slug)
    harness.api(public, "/api/v1/supply/providers/credit",
                {"provider_id": provider["id"], "amount": "1", "idempotency_key": str(uuid.uuid4())}, token)
    offer = {"model_id": model["id"], "provider_id": provider["id"],
             "upstream_model": "upstream-" + upstream, "protocols": [upstream],
             "input_price": "1", "output_price": "0", "cached_input_price": "0.5",
             "max_input_tokens": 128000, "max_output_tokens": 100,
             "max_billable_input_tokens": 1000, "weight": weight, "enabled": True}
    if upstream == "openai_decisions":
        offer["cache_write_price"] = "3"
    harness.api(public, "/api/v1/supply/model-offers/upsert", offer, token)
    return provider


def request(gateway, fixture, model, entry, request_id):
    body = ({"model": model, "input": "ticket", "questions": [{"type": "predicate", "name": "urgent", "instructions": "urgent?"}]}
            if entry == "openai_decisions" else
            {"model": model, "state": "ticket", "questions": {"urgent": {"type": "noul", "instructions": "urgent?"}}})
    return harness.http_json(gateway, PATHS[entry], body, fixture["secret"], request_id, timeout=30)


def callback_state(inner, mode):
    state = harness.CallbackState(inner)
    state.mode = mode
    state.release_ack.set()
    harness.CallbackHandler.state = state
    return state


def assert_settled(pg, request_id, entry, upstream, expected_purchase, expected_retail):
    family = "openai" if upstream == "openai_decisions" else "typesafe"
    record = json.loads(harness.sql_request(pg, request_id,
        "SELECT row_to_json(t)::text FROM (SELECT family,request_path,provider_usage,input_tokens,"
        "cached_tokens,cache_write_tokens,output_tokens,reasoning_tokens,cost_usd,original_cost_usd,settled "
        "FROM usage_records WHERE request_id='{request_id}') t"))
    harness.check(record["family"] == family and record["request_path"] == PATHS[entry] and
                  record["provider_usage"] == native_usage(upstream, entry != upstream) and record["settled"],
                  f"native decision usage mismatch: {record}")
    expected_counts = ((5, 2, 3, 1, 1) if upstream == "openai_decisions" and entry == upstream
                       else (10, 0, 0, 2, 0))
    actual_counts = tuple(record[name] for name in ("input_tokens", "cached_tokens",
                                                  "cache_write_tokens", "output_tokens", "reasoning_tokens"))
    harness.check(actual_counts == expected_counts, f"native decision token counts differ: {record}")
    harness.check(Decimal(str(record["original_cost_usd"])) == expected_purchase and
                  Decimal(str(record["cost_usd"])) == expected_retail, "decision purchase/retail price mismatch")
    harness.check(harness.sql_request(pg, request_id,
        "SELECT count(*) FROM usage_records WHERE request_id='{request_id}'") == "1",
        "decision usage was duplicated")
    route = harness.sql_request(pg, request_id,
        "SELECT entry_protocol,upstream_protocol,protocol FROM supply_reservations WHERE request_id='{request_id}'")
    harness.check(route == "|".join((entry, upstream, family)), "frozen decision route mismatch")
    ledger = harness.sql_request(pg, request_id,
        "SELECT count(*),min(settled_cost)::text FROM supply_ledger WHERE kind='settle' AND reservation_id IN "
        "(SELECT id FROM supply_reservations WHERE request_id='{request_id}')").split("|")
    budget = harness.sql_request(pg, request_id,
        "SELECT count(*),min(actual_amount)::text,min(status) FROM spend_budget_reservations WHERE request_id='{request_id}'").split("|")
    harness.check(ledger[0] == "1" and Decimal(ledger[1]) == expected_purchase and
                  budget[0] == "1" and Decimal(budget[1]) == expected_retail and budget[2] == "settled",
                  "decision dual ledgers were not settled once")


def assert_unknown(pg, request_id):
    for table in ("supply_reservations", "spend_budget_reservations"):
        harness.check(harness.sql_request(pg, request_id,
            f"SELECT count(*) FROM {table} WHERE request_id='{{request_id}}' AND status='unknown'") == "1",
            f"{table} did not retain unknown hold")
    harness.check(harness.sql_request(pg, request_id,
        "SELECT count(*) FROM supply_ledger WHERE kind IN ('release','settle') AND reservation_id IN "
        "(SELECT id FROM supply_reservations WHERE request_id='{request_id}')") == "0",
        "unknown supplier hold was released")
    harness.check(harness.sql_request(pg, request_id,
        "SELECT count(*) FROM usage_records WHERE request_id='{request_id}' AND NOT settled "
        "AND delivery_status='unknown'") == "1",
        "unverified decision was reported as settled")
    facts = harness.sql_request(pg, request_id,
        "SELECT count(*) FROM supply_usage_review_facts WHERE reservation_id IN "
        "(SELECT id FROM supply_reservations WHERE request_id='{request_id}') AND resolved_at IS NULL")
    if facts != "1":
        record = harness.sql_request(pg, request_id,
            "SELECT row_to_json(t)::text FROM (SELECT family,provider_usage,input_tokens,output_tokens,"
            "delivery_status,settled FROM usage_records WHERE request_id='{request_id}') t")
        raise AssertionError(f"unknown native usage has {facts} review facts; usage record: {record}")


def run_cases(gateway, inner, public, pg, fixture):
    for entry, upstream in CASES:
        model_slug = "decision-e2e-" + entry + "-" + upstream
        token = fixture["admin_token"]
        harness.api(public, "/api/v1/supply/models/upsert",
                    {"slug": model_slug, "display_name": model_slug, "context_window": 128000,
                     "exposed_protocols": [entry], "employee_input_price": "2", "employee_output_price": "0",
                     "employee_cached_input_price": "1", "employee_cache_write_price": "4"}, token)
        model = next(item for item in harness.api(public, "/api/v1/supply/models", token=token)["items"]
                     if item["slug"] == model_slug)
        secret = "fixture-" + secrets.token_hex(16)
        primary_state = ProviderState(upstream, entry, secret)
        primary = harness.ManagedServer(provider_handler(primary_state))
        alternate_state = ProviderState(upstream, entry, "fixture-" + secrets.token_hex(16))
        alternate = harness.ManagedServer(provider_handler(alternate_state))
        try:
            create_supplier(public, fixture, model_slug + "-primary", upstream, primary, secret, model, 10)
            create_supplier(public, fixture, model_slug + "-fallback", upstream, alternate, alternate_state.secret, model, 5)
            code, listing = harness.http_json(gateway, "/v1/models", token=fixture["secret"])
            harness.check(code == 200 and model_slug in [item["id"] for item in listing["data"]],
                          f"decision model absent from public catalog: HTTP {code}")
            for mode in ("success", "missing_id", "invalid_usage", "retry"):
                primary_state.mode = mode
                state = callback_state(inner, "drop_first" if mode == "success" else "forward")
                request_id = str(uuid.uuid4())
                before = len(primary_state.calls)
                code, response = request(gateway, fixture, model_slug, entry, request_id)
                harness.check(not primary_state.errors and not alternate_state.errors,
                              f"mock decision dispatch failed: {primary_state.errors + alternate_state.errors}")
                harness.check(len(primary_state.calls) == before + 1 and not alternate_state.calls,
                              f"decision request retried or misrouted: HTTP {code} {response}")
                harness.check(len(state.reserves) == 1 and state.reserves[0][0]["entry_protocol"] == entry and
                              state.reserves[0][2]["data"]["upstream_protocol"] == upstream,
                              "decision reserve contract or route changed")
                if mode == "success":
                    expected_answers = ([{"type": "predicate", "name": "urgent", "probability": 0.9}]
                                        if entry == "openai_decisions" else
                                        {"urgent": {"type": "noul", "noul": 0.9}})
                    harness.check(code == 200 and response.get("answers") == expected_answers,
                                  f"decision client response failed: {code} {response}")
                    harness.check(len(state.reports) == 2 and state.reports[0] == state.reports[1] and
                                  state.first_ack[0] == 200 and state.retry_ack[0] == 200,
                                  "lost ACK changed report or duplicated callback")
                    purchase, retail = prices(upstream, entry != upstream)
                    assert_settled(pg, request_id, entry, upstream, purchase, retail)
                elif mode in ("missing_id", "invalid_usage"):
                    harness.check(code == 502 and state.reports, f"unverified decision was accepted: {code} {response}")
                    assert_unknown(pg, request_id)
                else:
                    harness.check(code == 503 and len(state.reserves) == 1 and
                                  harness.sql_request(pg, request_id,
                                      "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}'") == "1",
                                  f"decision retry was attempted: {code} {response}")
                print(f"PASS: {entry} -> {upstream} {mode}", flush=True)
        finally:
            alternate.close()
            primary.close()


if __name__ == "__main__":
    harness.main(extra_cases=run_cases, run_baseline=False)
