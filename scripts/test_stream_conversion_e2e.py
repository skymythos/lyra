#!/usr/bin/env python3
"""Exercise converted streams using disposable local services and real settlement.

Requires locally built Gateway and Platform binaries; the shared harness creates
and removes its own PostgreSQL and Redis containers, services and credentials.
"""
import http.client
import json
import secrets
import threading
import urllib.parse
import uuid
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from http.server import BaseHTTPRequestHandler

import test_usage_settlement_e2e as harness
import test_protocol_conversion_e2e as common


class Provider:
    def __init__(self, family, protocol, secret):
        self.family, self.protocol, self.secret = family, protocol, secret
        self.mode = "success"
        self.calls = []
        self.errors = []
        self.first = threading.Event()
        self.release = threading.Event()
        self.lock = threading.Lock()


def frame(event, value):
    prefix = f"event: {event}\n" if event else ""
    return (prefix + "data: " + json.dumps(value, separators=(",", ":")) + "\n\n").encode()


def upstream_frames(family, model, invalid=False):
    if family == "anthropic":
        usage = {"input_tokens": 800, "output_tokens": 0, "cache_read_input_tokens": 200}
        tail = {"output_tokens": 100}
        if invalid:
            tail["oversized"] = "x" * 70000
        return [
            frame("message_start", {"type": "message_start", "message": {"id": "msg-fixture", "type": "message", "role": "assistant", "model": model, "content": [], "stop_reason": None, "stop_sequence": None, "usage": usage}}),
            frame("content_block_start", {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}}),
            frame("content_block_delta", {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "converted"}}),
            frame("content_block_stop", {"type": "content_block_stop", "index": 0}),
            frame("message_delta", {"type": "message_delta", "delta": {"stop_reason": "end_turn", "stop_sequence": None}, "usage": tail}),
            frame("message_stop", {"type": "message_stop"}),
        ]
    base = {"id": "chat-fixture", "object": "chat.completion.chunk", "model": model}
    usage = common.native_usage(family)
    if invalid:
        usage["total_tokens"] = 9999
    return [
        frame(None, dict(base, choices=[{"index": 0, "delta": {"content": "converted"}, "finish_reason": None}])),
        frame(None, dict(base, choices=[{"index": 0, "delta": {}, "finish_reason": "stop"}])),
        frame(None, dict(base, choices=[], usage=usage)),
        b"data: [DONE]\n\n",
    ]


def provider_handler(state):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_POST(self):
            try:
                body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))))
                with state.lock:
                    state.calls.append((self.path, body))
                    mode = state.mode
                harness.check(self.path == common.PATHS[state.protocol] and body.get("stream") is True,
                              "unexpected upstream stream route")
                expected = self.headers.get("x-api-key") if state.family == "anthropic" else self.headers.get("Authorization", "").removeprefix("Bearer ")
                harness.check(expected == state.secret, "incorrect upstream authentication")
                if mode == "reject":
                    data = b'{"error":{"message":"fixture overload"}}'
                    self.send_response(503)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("request-id", "provider-fixture")
                    self.send_header("Content-Length", str(len(data)))
                    self.end_headers()
                    self.wfile.write(data)
                    return
                frames = upstream_frames(state.family, body["model"], mode == "invalid")
                wire = b"".join(frames)
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                if mode != "missing_id":
                    self.send_header("request-id", "provider-fixture")
                self.send_header("Content-Length", str(len(wire) + (100 if mode == "truncated" else 0)))
                self.end_headers()
                if mode == "truncated":
                    self.wfile.write(frames[0])
                    self.wfile.flush()
                    self.close_connection = True
                    return
                if mode == "cancel":
                    self.wfile.write(frames[0])
                    self.wfile.flush()
                    state.first.set()
                    harness.check(state.release.wait(10), "cancel fixture was not released")
                    self.wfile.write(b"".join(frames[1:]))
                else:
                    self.wfile.write(wire)
                self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError):
                self.close_connection = True
            except Exception as error:
                with state.lock:
                    state.errors.append(str(error))
                self.close_connection = True
    return Handler


def open_stream(gateway, fixture, model, entry, request_id):
    payload = {"model": model, "stream": True}
    payload["input" if entry == "openai_responses" else "messages"] = (
        "Answer " * 220 if entry == "openai_responses" else [{"role": "user", "content": "Answer " * 220}])
    payload["max_output_tokens" if entry == "openai_responses" else "max_tokens"] = 100
    parsed = urllib.parse.urlparse(gateway)
    connection = http.client.HTTPConnection(parsed.hostname, parsed.port, timeout=25)
    connection.request("POST", common.PATHS[entry], body=json.dumps(payload).encode(), headers={
        "Content-Type": "application/json", "Authorization": "Bearer " + fixture["secret"], "X-Request-ID": request_id})
    return connection, connection.getresponse()


def read_wire(response):
    try:
        return response.read()
    except (http.client.IncompleteRead, ConnectionError, OSError) as error:
        return getattr(error, "partial", b"")


def verify_sse(wire, entry, model):
    events = []
    for block in wire.decode().split("\n\n"):
        for line in block.splitlines():
            if line.startswith("data: ") and line[6:] != "[DONE]":
                events.append(json.loads(line[6:]))
    types = [event.get("type") for event in events]
    terminal = "response.completed" if entry == "openai_responses" else "message_stop"
    start = "response.created" if entry == "openai_responses" else "message_start"
    delta = "response.output_text.delta" if entry == "openai_responses" else "content_block_delta"
    harness.check(start in types and delta in types and terminal in types and
                  types.index(start) < types.index(delta) < types.index(terminal),
                  f"incorrect SSE event order: {types}")
    harness.check(b"converted" in wire and model.encode() in wire and b"-upstream" not in wire,
                  "client stream text or public model alias differs")
    if entry == "anthropic_messages":
        usage = next(event["message"]["usage"] for event in events if event.get("type") == "message_start")
        harness.check(usage["input_tokens"] == 800 and usage["cache_read_input_tokens"] == 200 and
                      usage["cache_creation_input_tokens"] == 0 and usage["cache_creation"] is None,
                      "Messages stream cache token buckets differ from native Chat usage")


def report_for(state, request_id):
    harness.wait_until(lambda: bool(state.reports), "Gateway usage report")
    report = json.loads(state.reports[-1])
    harness.check(report["request_id"] == request_id, "incorrect report request ID")
    return report


def run_cases(gateway, inner, public, pg, fixture):
    owned = []
    setups = []
    spent = Decimal(0)
    try:
        for name, entry, upstream, family in common.EDGES:
            secret = "fixture-" + secrets.token_hex(16)
            provider = Provider(family, upstream, secret)
            server = harness.ManagedServer(provider_handler(provider))
            owned.append(server)
            supplier = common.create_provider(public, fixture, name, family, server.url, secret)
            harness.api(public, "/api/v1/supply/models/upsert", {"slug": name, "display_name": name,
                "employee_input_price": "3", "employee_output_price": "5", "employee_cached_input_price": "1",
                "exposed_protocols": [entry]}, fixture["admin_token"])
            model = next(item for item in harness.api(public, "/api/v1/supply/models", token=fixture["admin_token"])["items"] if item["slug"] == name)
            common.create_offer(public, fixture, model, supplier, upstream, name + "-upstream", 10)
            setups.append((name, entry, upstream, family, provider, supplier))
        for name, entry, upstream, family, provider, _supplier in setups:
            state = common.callback_state(inner, "drop_first")
            state.release_ack.clear()
            request_id = str(uuid.uuid4())
            received = bytearray()
            received_lock = threading.Lock()
            with ThreadPoolExecutor(max_workers=1) as pool:
                def run():
                    connection, response = open_stream(gateway, fixture, name, entry, request_id)
                    try:
                        while True:
                            chunk = response.read1(8192)
                            if not chunk:
                                break
                            with received_lock:
                                received.extend(chunk)
                        return response.status, bytes(received)
                    finally:
                        connection.close()
                future = pool.submit(run)
                try:
                    arrived = state.retry_arrived.wait(15)
                    detail = future.result() if not arrived and future.done() else None
                    harness.check(arrived, f"Platform ACK retry did not arrive: response={detail}, reserves={state.reserves}, calls={provider.calls}, errors={provider.errors}, reports={state.reports}")
                    harness.check(not future.done(), "terminal stream completed before Platform ACK")
                    with received_lock:
                        harness.check(b"response.completed" not in received and b"message_stop" not in received and b"[DONE]" not in received,
                                      "terminal frame was emitted before Platform ACK")
                    harness.check(state.first_ack[0] == 200 and state.retry_ack[0] == 200 and state.reports[0] == state.reports[1],
                                  "Platform ACK retry was not idempotent")
                finally:
                    state.release_ack.set()
                status, wire = future.result(timeout=15)
            harness.check(status == 200, f"converted stream failed: {status} {wire!r}")
            verify_sse(wire, entry, name)
            report = report_for(state, request_id)
            harness.check(report["is_stream"] and report["token_detail"]["usage"] == common.native_usage(family), "native stream usage differs")
            spent += common.RETAIL
            common.assert_native_settlement(pg, request_id, entry, upstream, family, spent, "success", "completed")
            print(f"PASS: {name} SSE, ACK and real dual-ledger settlement", flush=True)
        name, entry, _, _, provider, _supplier = setups[0]
        state = common.callback_state(inner, "reject")
        request_id = str(uuid.uuid4())
        connection, response = open_stream(gateway, fixture, name, entry, request_id)
        wire = read_wire(response)
        connection.close()
        harness.check(state.reject_ack and state.reject_ack[0] >= 400 and state.reports,
                      "injected Platform ACK rejection was not observed")
        harness.check(b"response.completed" not in wire and b"message_stop" not in wire and b"[DONE]" not in wire,
                      "rejected Platform ACK emitted terminal frame")
        print(f"PASS: {name} rejected Platform ACK suppresses terminal", flush=True)
        previous_request = request_id
        for name, entry, upstream, family, provider, supplier in setups:
            for mode in ("missing_id", "truncated", "invalid", "cancel", "reject"):
                provider.mode = mode
                provider.first.clear()
                provider.release.clear()
                state = common.callback_state(inner, "forward")
                request_id = str(uuid.uuid4())
                before = len(provider.calls)
                previous_buckets = harness.budget_buckets_for_request(pg, previous_request)
                supplier_id = common.raw_id(supplier["id"])
                previous_balance = Decimal(harness.sql(pg, f"SELECT available_balance::text FROM supply_providers WHERE id={supplier_id}"))
                connection, response = open_stream(gateway, fixture, name, entry, request_id)
                if mode == "cancel":
                    try:
                        harness.check(provider.first.wait(10), "upstream did not start before cancellation")
                        response.close()
                        connection.close()
                    finally:
                        provider.release.set()
                    harness.wait_until(lambda: bool(state.reports), "cancelled stream drain")
                else:
                    wire = read_wire(response)
                    connection.close()
                report = report_for(state, request_id)
                harness.check(not provider.errors and len(provider.calls) == before + 1 and len(state.reserves) == 1,
                              f"{name} {mode}: repeated or failed provider call: {provider.errors}")
                harness.check(report["is_stream"], "stream status was lost")
                if mode in ("missing_id", "truncated", "invalid"):
                    harness.check(report["delivery_status"] == "unknown", f"{mode} was not unknown")
                    harness.check(b"response.completed" not in wire and b"message_stop" not in wire, "unknown stream emitted terminal")
                    harness.check(len(state.reports[-1]) < 65536, "unknown report exceeded Platform limit")
                    harness.check(harness.sql_request(pg, request_id, "SELECT count(*) FROM usage_records WHERE request_id='{request_id}' AND NOT settled AND delivery_status='unknown'") == "1", "unknown usage not durably recorded")
                    harness.check(harness.sql_request(pg, request_id, "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}' AND status='unknown'") == "1", "unknown supply hold not retained")
                    harness.check(harness.sql_request(pg, request_id, "SELECT count(*) FROM supply_ledger WHERE kind IN ('release','settle') AND reservation_id IN (SELECT id FROM supply_reservations WHERE request_id='{request_id}')") == "0", "unknown provider charge was finalized")
                    harness.check(harness.sql_request(pg, request_id, "SELECT count(*) FROM spend_budget_reservations WHERE request_id='{request_id}' AND status='unknown' AND actual_amount IS NULL") == "1", "unknown spend reservation was not frozen")
                    reserved_amount = Decimal(harness.sql_request(pg, request_id, "SELECT reserved_amount::text FROM spend_budget_reservations WHERE request_id='{request_id}'"))
                    allocated = harness.sql_request(pg, request_id, "SELECT scope_type, count(*), min(reserved_amount)::text, max(reserved_amount)::text, max(settled_amount)::text FROM spend_budget_allocations WHERE reservation_id IN (SELECT id FROM spend_budget_reservations WHERE request_id='{request_id}') GROUP BY scope_type ORDER BY scope_type")
                    allocations = [(scope, int(count), Decimal(minimum), Decimal(maximum), Decimal(settled)) for scope, count, minimum, maximum, settled in (row.split("|") for row in allocated.splitlines())]
                    harness.check(reserved_amount > 0 and len(allocations) == 2 and [row[0] for row in allocations] == ["apikey", "user"] and all(count == 3 and minimum == maximum == reserved_amount and settled == 0 for _, count, minimum, maximum, settled in allocations), "unknown member/key allocations were not frozen")
                    buckets = harness.budget_buckets_for_request(pg, request_id)
                    harness.check(len(previous_buckets) == len(buckets) == 6 and all((scope, days, prior_spent) == (current_scope, current_days, current_spent) and prior_spent == spent and current_reserved == prior_reserved + reserved_amount for (scope, days, prior_spent, prior_reserved), (current_scope, current_days, current_spent, current_reserved) in zip(previous_buckets, buckets)), "unknown changed cumulative spend or failed to freeze both budget scopes")
                    held = Decimal(harness.sql_request(pg, request_id, "SELECT reserved_amount::text FROM supply_reservations WHERE request_id='{request_id}'"))
                    balance = Decimal(harness.sql(pg, f"SELECT available_balance::text FROM supply_providers WHERE id={supplier_id}"))
                    harness.check(held > 0 and balance == previous_balance - held, "unknown supplier balance did not retain exactly its hold")
                    if mode == "invalid" and family == "anthropic":
                        usage = report["token_detail"]["usage"]
                        harness.check(usage.get("input_tokens") == 800 and usage.get("cache_read_input_tokens") == 200 and
                                      "oversized" not in usage and report.get("response_model") == name + "-upstream",
                                      "oversized raw usage lost safe input/cache/model facts")
                elif mode == "cancel":
                    harness.check(report["delivery_status"] == "cancelled_by_client", f"cancel drain outcome: {report['delivery_status']}")
                    harness.check(report["token_detail"]["usage"] == common.native_usage(family), "cancel drain lost native usage")
                    harness.wait_until(lambda: harness.sql_request(pg, request_id, "SELECT count(*) FROM usage_records WHERE request_id='{request_id}' AND settled AND delivery_status='cancelled_by_client'") == "1", "cancelled Platform settlement commit")
                    usage = harness.sql_request(pg, request_id, "SELECT count(*),min(cost_usd)::text,min(original_cost_usd)::text FROM usage_records WHERE request_id='{request_id}' AND settled AND delivery_status='cancelled_by_client'").split("|")
                    harness.check(usage[0] == "1" and Decimal(usage[1]) == common.RETAIL and Decimal(usage[2]) == common.PURCHASE, "cancelled usage retail/procurement amounts differ")
                    ledger = harness.sql_request(pg, request_id, "SELECT count(*),min(settled_cost)::text FROM supply_ledger WHERE kind='settle' AND reservation_id IN (SELECT id FROM supply_reservations WHERE request_id='{request_id}')").split("|")
                    harness.check(ledger[0] == "1" and Decimal(ledger[1]) == common.PURCHASE, "cancelled provider charge did not settle once at native price")
                    budget = harness.sql_request(pg, request_id, "SELECT count(*),min(actual_amount)::text,min(status) FROM spend_budget_reservations WHERE request_id='{request_id}'").split("|")
                    harness.check(budget[0] == "1" and Decimal(budget[1]) == common.RETAIL and budget[2] == "settled", "cancelled spend reservation did not settle exactly")
                    allocated = harness.sql_request(pg, request_id, "SELECT scope_type,count(*),min(settled_amount)::text,max(settled_amount)::text FROM spend_budget_allocations WHERE reservation_id IN (SELECT id FROM spend_budget_reservations WHERE request_id='{request_id}') GROUP BY scope_type ORDER BY scope_type")
                    allocations = [(scope, int(count), Decimal(minimum), Decimal(maximum)) for scope, count, minimum, maximum in (row.split("|") for row in allocated.splitlines())]
                    harness.check(allocations == [(scope, 3, common.RETAIL, common.RETAIL) for scope in ("apikey", "user")], "cancelled allocation settlement differs across member/key budgets")
                    buckets = harness.budget_buckets_for_request(pg, request_id)
                    spent += common.RETAIL
                    harness.check(len(previous_buckets) == len(buckets) == 6 and all((scope, days) == (current_scope, current_days) and prior_spent + common.RETAIL == current_spent == spent and current_reserved == prior_reserved for (scope, days, prior_spent, prior_reserved), (current_scope, current_days, current_spent, current_reserved) in zip(previous_buckets, buckets)), "cancelled settlement did not release its holds and update both budget scopes")
                    balance = Decimal(harness.sql(pg, f"SELECT available_balance::text FROM supply_providers WHERE id={supplier_id}"))
                    harness.check(balance == previous_balance - common.PURCHASE, "cancelled provider balance differs from native price")
                else:
                    harness.check(response.status == 503 and len(state.reserves) == 1, "503 caused retry")
                previous_request = request_id
                print(f"PASS: {name} {mode}", flush=True)
    finally:
        for _, _, _, _, provider, _supplier in setups:
            provider.release.set()
        for server in reversed(owned):
            server.close()


if __name__ == "__main__":
    harness.main(extra_cases=run_cases, run_baseline=False)
