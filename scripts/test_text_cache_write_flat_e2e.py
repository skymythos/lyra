#!/usr/bin/env python3
"""Exercise flat_total_v1 with disposable real Gateway, Platform and stores."""
import http.client
import json
import secrets
import threading
import urllib.parse
import uuid
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from http.server import BaseHTTPRequestHandler

import test_usage_settlement_e2e as h
import test_protocol_conversion_e2e as common
import test_stream_conversion_e2e as stream

PATHS = {"openai_chat_completions": "/v1/chat/completions", "openai_responses": "/v1/responses", "anthropic_messages": "/v1/messages"}
ENTRIES = tuple(PATHS)


class Provider:
    def __init__(self, secret):
        self.secret = secret
        self.mode = "success"
        self.write = 100
        self.entered = threading.Event()
        self.release = threading.Event()
        self.calls = []
        self.errors = []
        self.lock = threading.Lock()


def native_usage(write, invalid=False):
    return {"prompt_tokens": 1000, "completion_tokens": 100, "total_tokens": 1101 if invalid else 1100,
            "prompt_tokens_details": {"cached_tokens": 200, "cache_write_tokens": write}}


def provider_handler(state):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_POST(self):
            try:
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                with state.lock:
                    state.calls.append((self.path, body))
                    mode, write = state.mode, state.write
                h.check(self.path == "/v1/chat/completions" and self.headers.get("Authorization") == "Bearer " + state.secret,
                        "unexpected provider path or credential")
                state.entered.set()
                h.check(state.release.wait(15), "mock provider release timed out")
                if mode == "reject":
                    raw = b'{"error":{"message":"temporary overload"}}'
                    status, content_type = 503, "application/json"
                elif body.get("stream"):
                    base = {"id": "chat-flat", "object": "chat.completion.chunk", "model": body["model"]}
                    raw = b"".join([
                        stream.frame(None, dict(base, choices=[{"index": 0, "delta": {"content": "converted"}, "finish_reason": None}])),
                        stream.frame(None, dict(base, choices=[{"index": 0, "delta": {}, "finish_reason": "stop"}])),
                        stream.frame(None, dict(base, choices=[], usage=native_usage(write, mode == "invalid"))),
                        b"data: [DONE]\n\n"])
                    status, content_type = 200, "text/event-stream"
                else:
                    value = {"id": "chat-flat", "object": "chat.completion", "model": body["model"],
                             "choices": [{"index": 0, "message": {"role": "assistant", "content": "converted"}, "finish_reason": "stop"}],
                             "usage": native_usage(write, mode == "invalid")}
                    raw = json.dumps(value).encode()
                    status, content_type = 200, "application/json"
                self.send_response(status)
                self.send_header("Content-Type", content_type)
                if mode != "missing_id":
                    self.send_header("x-request-id", "flat-provider-" + uuid.uuid4().hex)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
            except (BrokenPipeError, ConnectionResetError):
                self.close_connection = True
            except Exception as error:
                with state.lock:
                    state.errors.append(str(error))
                self.close_connection = True
    return Handler


def payload(model, entry, streaming):
    body = {"model": model, "stream": streaming}
    if entry == "openai_responses":
        body.update(input="Answer " * 220, max_output_tokens=100)
    else:
        body.update(messages=[{"role": "user", "content": "Answer " * 220}],
                    **({"max_tokens": 100} if entry == "anthropic_messages" else {"max_completion_tokens": 100}))
        if streaming and entry == "openai_chat_completions":
            body["stream_options"] = {"include_usage": True}
    return body


def request(gateway, fixture, model, entry, streaming, request_id, capture=None):
    parsed = urllib.parse.urlparse(gateway)
    conn = http.client.HTTPConnection(parsed.hostname, parsed.port, timeout=30)
    conn.request("POST", PATHS[entry], json.dumps(payload(model, entry, streaming)).encode(),
                 {"Content-Type": "application/json", "Authorization": "Bearer " + fixture["secret"], "X-Request-ID": request_id})
    response = conn.getresponse()
    try:
        if capture is None:
            wire = stream.read_wire(response)
        else:
            received, lock = capture
            while chunk := response.read1(8192):
                with lock:
                    received.extend(chunk)
            wire = bytes(received)
        return response.status, wire
    finally:
        conn.close()


def create_model(public, fixture, slug, entry, retail="4"):
    h.api(public, "/api/v1/supply/models/upsert", {"slug": slug, "display_name": slug,
          "employee_input_price": "3", "employee_output_price": "5", "employee_cached_input_price": "1",
          "employee_cache_write_flat_price": retail, "exposed_protocols": [entry]}, fixture["admin_token"])
    return next(item for item in h.api(public, "/api/v1/supply/models", token=fixture["admin_token"])["items"] if item["slug"] == slug)


def create_offer(public, fixture, model, provider, slug, purchase="3", contract="flat_total_v1", weight=10):
    body = {"model_id": model["id"], "provider_id": provider["id"], "upstream_model": slug + "-upstream",
            "protocols": ["openai_chat_completions"], "input_price": "1", "output_price": "2",
            "cached_input_price": "0.5", "cache_write_flat_price": purchase, "cache_write_pricing_contract": contract,
            "max_input_tokens": 128000, "max_output_tokens": 4096, "weight": weight, "enabled": True}
    h.api(public, "/api/v1/supply/model-offers/upsert", body, fixture["admin_token"])


def amounts(write, purchase=Decimal(3), retail=Decimal(4)):
    ordinary = Decimal(800 - write)
    return ((ordinary + Decimal(200) * Decimal("0.5") + Decimal(write) * purchase + Decimal(100) * 2) / Decimal(1000000),
            (ordinary * 3 + Decimal(200) + Decimal(write) * retail + Decimal(100) * 5) / Decimal(1000000))


def reservation(pg, request_id):
    raw = h.sql_request(pg, request_id, "SELECT row_to_json(t)::text FROM (SELECT id,attempt,status,root_reservation_id,"
        "max_input_tokens,max_output_tokens,reserved_amount,employee_reserved_amount,cache_write_pricing_contract,"
        "cache_write_flat_price,employee_cache_write_flat_price FROM supply_reservations WHERE request_id='{request_id}' ORDER BY attempt DESC LIMIT 1) t")
    return json.loads(raw)


def assert_hold(row, bound, purchase, retail):
    h.check(row["cache_write_pricing_contract"] == "flat_total_v1" and Decimal(str(row["cache_write_flat_price"])) == purchase and
            Decimal(str(row["employee_cache_write_flat_price"])) == retail, f"flat quote was not frozen: {row}")
    p = (Decimal(bound) * max(Decimal(1), Decimal("0.5"), purchase) + Decimal(100) * 2) / Decimal(1000000)
    r = (Decimal(bound) * max(Decimal(3), Decimal(1), retail) + Decimal(100) * 5) / Decimal(1000000)
    h.check(Decimal(str(row["reserved_amount"])) == p and Decimal(str(row["employee_reserved_amount"])) == r,
            f"hold does not use maximum eligible flat/input rate: {row}, expected {p}/{r}")


def assert_financial_balances(pg):
    # The harness owns this entire database. Check money actually available to
    # suppliers and all member/key periods, not only reservation metadata.
    mismatches = h.sql(pg, """
        WITH credits AS (
            SELECT provider_id, sum(amount) amount FROM supply_ledger
            WHERE kind='credit' GROUP BY provider_id
        ), charges AS (
            SELECT provider_id, sum(CASE
                WHEN status='settled' THEN settled_amount
                WHEN status IN ('reserved','unknown') THEN reserved_amount
                ELSE 0 END) amount FROM supply_reservations GROUP BY provider_id
        )
        SELECT count(*) FROM supply_providers p
        LEFT JOIN credits c ON c.provider_id=p.id
        LEFT JOIN charges r ON r.provider_id=p.id
        WHERE p.available_balance <> COALESCE(c.amount,0)-COALESCE(r.amount,0)
    """)
    h.check(mismatches == "0", "supplier balance differs from credits minus settled and held amounts")
    mismatches = h.sql(pg, """
        WITH totals AS (
            SELECT COALESCE(sum(actual_amount) FILTER (WHERE status='settled'),0) spent,
                   COALESCE(sum(reserved_amount) FILTER (WHERE status IN ('reserved','unknown')),0) reserved
            FROM spend_budget_reservations
        )
        SELECT count(*) FROM spend_budget_buckets b CROSS JOIN totals t
        WHERE b.spent_amount<>t.spent OR b.reserved_amount<>t.reserved
    """)
    h.check(mismatches == "0", "member/key period buckets differ from settled and held retail amounts")
    periods = h.sql(pg, "SELECT scope_type,period_days FROM spend_budget_buckets ORDER BY scope_type,period_days").splitlines()
    h.check(periods == [f"{scope}|{days}" for scope in ("apikey", "user") for days in (1, 7, 30)],
            "member/key 1/7/30-day budget buckets are missing or duplicated")


def assert_unknown_holds(pg, request_id):
    for table in ("supply_reservations", "spend_budget_reservations"):
        h.check(h.sql_request(pg, request_id,
                f"SELECT count(*) FROM {table} WHERE request_id='{{request_id}}' AND status='unknown'") == "1",
                f"unknown usage lost the {table} hold")
    h.check(h.sql_request(pg, request_id,
            "SELECT count(*) FROM supply_ledger WHERE kind IN ('settle','release') AND reservation_id IN "
            "(SELECT id FROM supply_reservations WHERE request_id='{request_id}')") == "0",
            "unknown usage settled or released the supplier hold")
    h.check(h.sql_request(pg, request_id,
            "SELECT count(*) FROM usage_records WHERE request_id='{request_id}' AND NOT settled "
            "AND delivery_status='unknown'") == "1", "unknown usage was marked settled")
    assert_financial_balances(pg)


def assert_waiting_for_ack(callback, future, capture):
    h.check(callback.retry_arrived.wait(15), "Platform ACK retry did not arrive")
    h.check(not future.done(), "client response completed before Platform ACK")
    received, lock = capture
    with lock:
        wire = bytes(received)
    # Inspect complete SSE data lines; the last read can end mid-frame.
    for line in wire.split(b"\n")[:-1]:
        if not line.startswith(b"data: "):
            continue
        data = line[6:].strip()
        h.check(data != b"[DONE]", "native stream terminated before Platform ACK")
        event = json.loads(data)
        h.check(event.get("type") not in ("response.completed", "response.incomplete", "message_stop"),
                "converted stream terminated before Platform ACK")
    h.check(callback.first_ack[0] == callback.retry_ack[0] == 200 and
            callback.first_ack[1].get("settled") is True and callback.retry_ack[1].get("settled") is True,
            "Platform ACK did not confirm settlement")


def assert_settlement(pg, request_id, write, purchase=Decimal(3), retail=Decimal(4)):
    p, r = amounts(write, purchase, retail)
    raw = h.sql_request(pg, request_id, "SELECT row_to_json(t)::text FROM (SELECT provider_usage,input_tokens,cached_tokens,cache_write_tokens,output_tokens,original_cost_usd,cost_usd,settled FROM usage_records WHERE request_id='{request_id}') t")
    row = json.loads(raw)
    h.check(row["provider_usage"] == native_usage(write) and (row["input_tokens"], row["cached_tokens"], row["cache_write_tokens"], row["output_tokens"]) == (800-write, 200, write, 100) and row["settled"], f"native usage mismatch: {row}")
    h.check(Decimal(str(row["original_cost_usd"])) == p and Decimal(str(row["cost_usd"])) == r, f"wrong flat costs: {row}; expected {p}/{r}")
    ledger = h.sql_request(pg, request_id, "SELECT count(*),min(settled_cost)::text FROM supply_ledger WHERE kind='settle' AND reservation_id IN (SELECT id FROM supply_reservations WHERE request_id='{request_id}')").split("|")
    budget = h.sql_request(pg, request_id, "SELECT count(*),min(actual_amount)::text,min(status) FROM spend_budget_reservations WHERE request_id='{request_id}'").split("|")
    h.check(ledger[0] == "1" and Decimal(ledger[1]) == p and budget[0] == "1" and Decimal(budget[1]) == r and budget[2] == "settled", "dual ledger not settled once")
    assert_financial_balances(pg)


def assert_client_usage(wire, entry, streaming, write):
    if streaming:
        events = [json.loads(line[6:]) for line in wire.decode().splitlines()
                  if line.startswith("data: ") and line[6:] != "[DONE]"]
        if entry == "openai_chat_completions":
            usage = next(event["usage"] for event in events if event.get("usage"))
        elif entry == "openai_responses":
            usage = next(event["response"]["usage"] for event in events if event.get("type") == "response.completed")
        else:
            usage = next(event["message"]["usage"] for event in events if event.get("type") == "message_start")
    else:
        usage = json.loads(wire)["usage"]
    if entry == "openai_chat_completions":
        h.check(usage == native_usage(write), f"native client usage changed: {usage}")
    elif entry == "openai_responses":
        h.check(usage["input_tokens"] == 1000 and usage["input_tokens_details"]["cached_tokens"] == 200 and usage["input_tokens_details"]["cache_write_tokens"] == write, f"Responses client usage changed: {usage}")
    else:
        h.check(usage["input_tokens"] == 800-write and usage["cache_read_input_tokens"] == 200 and usage["cache_creation_input_tokens"] == write and usage["cache_creation"] is None, f"Messages cache buckets changed: {usage}")


def run_null_audit_cases(gateway, inner, public, pg, fixture):
    cases = (
        ("total", {"prompt_tokens": 1000, "completion_tokens": 100, "total_tokens": None}),
        ("input", {"prompt_tokens": None, "completion_tokens": 100, "input_tokens_details": {"cached_tokens": 20}}),
        ("cache", {"prompt_tokens": 1000, "completion_tokens": 100,
                   "prompt_tokens_details": {"cached_tokens": None, "cache_write_tokens": None}}),
    )
    for label, usage in cases:
        slug = "flat-null-audit-" + label
        model = create_model(public, fixture, slug, "openai_chat_completions")
        state = Provider("fixture-" + secrets.token_hex(16))
        state.mode = "invalid"
        state.release.set()
        server = h.ManagedServer(provider_handler(state))
        try:
            supplier = common.create_provider(public, fixture, slug, "openai", server.url, state.secret)
            create_offer(public, fixture, model, supplier, slug)
            callback = common.callback_state(inner, "forward")
            request_id = str(uuid.uuid4())
            request(gateway, fixture, slug, "openai_chat_completions", False, request_id)
            h.wait_until(lambda: bool(callback.reports), "initial audit report")
            assert_unknown_holds(pg, request_id)
            held = reservation(pg, request_id)

            # Report through the real authenticated Platform HTTP endpoint.
            # Allowed nulls must survive audit scrubbing; absent fields and
            # private fields must not be materialized into the retained fact.
            report = json.loads(callback.reports[-1])
            report["token_detail"]["usage"] = dict(usage, account_id="private-fixture", private=None)
            for _ in range(2):
                status, result = h.http_json(inner, h.USAGE_PATH, report, fixture["callback_token"])
                h.check(status == 200 and result.get("recorded") is True and result.get("settled") is False,
                        "null audit was not acknowledged as an unsettled fact")
            facts = json.loads(h.sql_request(pg, request_id,
                "SELECT json_agg(provider_usage)::text FROM supply_usage_review_facts WHERE request_id='{request_id}'"))
            h.check(len(facts) == 2 and usage in facts,
                    f"allowed nulls or missing fields changed, or duplicate audit was written: {facts}")
            h.check(all("private" not in fact and "account_id" not in fact for fact in facts),
                    "private fields leaked into the audit")
            h.check(reservation(pg, request_id) == held, "null audit changed the frozen monetary hold")
            assert_unknown_holds(pg, request_id)

            confirmation = json.loads(callback.reports[-1])
            confirmation.update(status="success", delivery_status="completed")
            confirmation["token_detail"]["usage"] = native_usage(100)
            for _ in range(2):
                h.duplicate_raw_report(inner, fixture["callback_token"], json.dumps(confirmation).encode())
            assert_settlement(pg, request_id, 100)
            h.check(h.sql_request(pg, request_id,
                    "SELECT count(*) FROM supply_usage_review_facts WHERE request_id='{request_id}' "
                    "AND resolved_at IS NULL") == "0", "corrected usage left pending audit facts")
            print(f"PASS: null audit {label}, redaction, held balances and idempotent correction", flush=True)
        finally:
            state.release.set()
            server.close()


def run_cases(gateway, inner, public, pg, fixture):
    servers, providers = [], []
    try:
        for entry in ENTRIES:
            for streaming in (False, True):
                slug = "flat-" + entry.replace("_", "-") + ("-stream" if streaming else "-plain")
                model = create_model(public, fixture, slug, entry)
                state = Provider("fixture-" + secrets.token_hex(16))
                server = h.ManagedServer(provider_handler(state)); servers.append(server); providers.append(state)
                provider = common.create_provider(public, fixture, slug, "openai", server.url, state.secret)
                create_offer(public, fixture, model, provider, slug)
                for write in (100, 0):
                    state.write, state.mode = write, "success"
                    state.entered.clear(); state.release.clear()
                    callback = common.callback_state(inner, "drop_first")
                    callback.release_ack.clear()
                    capture = (bytearray(), threading.Lock())
                    request_id = str(uuid.uuid4())
                    with ThreadPoolExecutor(max_workers=1) as pool:
                        future = pool.submit(request, gateway, fixture, slug, entry, streaming, request_id, capture)
                        try:
                            h.check(state.entered.wait(10), f"{slug} supplier was not dispatched")
                            row = reservation(pg, request_id)
                            bound = callback.reserves[0][0]["input_bound"]
                            assert_hold(row, bound, Decimal(3), Decimal(4))
                            assert_financial_balances(pg)
                            if write == 100:
                                model_id = common.raw_id(model["id"])
                                h.sql(pg, f"UPDATE supply_models SET employee_cache_write_flat_price=99 WHERE id={model_id}")
                                h.sql_request(pg, request_id, "UPDATE supply_model_offers SET cache_write_flat_price=99 WHERE id=(SELECT offer_id FROM supply_reservations WHERE request_id='{request_id}')")
                            state.release.set()
                            assert_waiting_for_ack(callback, future, capture)
                        finally:
                            state.release.set()
                            callback.release_ack.set()
                        code, wire = future.result(timeout=25)
                    h.check(code == 200 and b"converted" in wire, f"{slug} request failed: {code} {wire!r}")
                    assert_client_usage(wire, entry, streaming, write)
                    h.check(len(callback.reports) == 2 and callback.reports[0] == callback.reports[1] and callback.first_ack[0] == 200 and callback.retry_ack[0] == 200, "ACK retry is not idempotent")
                    assert_settlement(pg, request_id, write)
                    if write == 100:
                        h.sql(pg, f"UPDATE supply_models SET employee_cache_write_flat_price=4 WHERE id={model_id}")
                        h.sql_request(pg, request_id, "UPDATE supply_model_offers SET cache_write_flat_price=3 WHERE id=(SELECT offer_id FROM supply_reservations WHERE request_id='{request_id}')")
                    print(f"PASS: {slug} write={write}, frozen quote, balances, delayed ACK and dual ledger", flush=True)
                # Missing ID and invalid native usage must retain both monetary holds.
                for mode in ("missing_id", "invalid"):
                    state.mode = mode; state.write = 100; state.release.set()
                    callback = common.callback_state(inner, "forward")
                    request_id = str(uuid.uuid4())
                    code, _wire = request(gateway, fixture, slug, entry, streaming, request_id)
                    h.wait_until(lambda: bool(callback.reports), "unknown report")
                    if mode == "invalid" and entry == "openai_chat_completions" and not streaming:
                        actual = h.sql_request(pg, request_id, "SELECT row_to_json(t)::text FROM (SELECT status,settled_amount,employee_settled_amount FROM supply_reservations WHERE request_id='{request_id}') t")
                        usage = h.sql_request(pg, request_id, "SELECT row_to_json(t)::text FROM (SELECT provider_usage,settled,delivery_status,original_cost_usd,cost_usd FROM usage_records WHERE request_id='{request_id}') t")
                        ledger = h.sql_request(pg, request_id, "SELECT kind,settled_cost::text FROM supply_ledger WHERE reservation_id IN (SELECT id FROM supply_reservations WHERE request_id='{request_id}') ORDER BY created_at")
                        if json.loads(actual)["status"] != "unknown":
                            raise AssertionError(f"native invalid total: HTTP {code}; Gateway report={callback.reports[-1].decode()}; Platform reserve={actual}; usage={usage}; ledger={ledger}")
                    h.wait_until(lambda: h.sql_request(pg, request_id, "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}' AND status='unknown'") == "1", "unknown reservation")
                    assert_unknown_holds(pg, request_id)
                    record = json.loads(h.sql_request(pg, request_id, "SELECT row_to_json(t)::text FROM (SELECT provider_usage,response_model,settled FROM usage_records WHERE request_id='{request_id}') t"))
                    h.check(not record["settled"] and record["provider_usage"] == native_usage(100, mode == "invalid") and record["response_model"] == slug + "-upstream", f"{mode} lost native facts before confirmation: {record}")
                    confirmation = json.loads(callback.reports[-1])
                    confirmation.update(status="success", delivery_status="completed")
                    if not confirmation.get("upstream_request_id"):
                        confirmation["upstream_request_id"] = "confirmed-provider-fixture"
                    confirmation["token_detail"]["usage"] = native_usage(100)
                    h.duplicate_raw_report(inner, fixture["callback_token"], json.dumps(confirmation).encode())
                    assert_settlement(pg, request_id, 100)
                    print(f"PASS: {slug} {mode}, unknown holds", flush=True)
        for scenario in ("zero_price", "missing_retail", "missing_purchase", "legacy_quote"):
            slug = "flat-" + scenario.replace("_", "-")
            flat = "0" if scenario == "zero_price" else "4"
            purchase = "0" if scenario == "zero_price" else "3"
            model = create_model(public, fixture, slug, "openai_responses", flat)
            state = Provider("fixture-" + secrets.token_hex(16))
            state.release.set()
            server = h.ManagedServer(provider_handler(state)); servers.append(server); providers.append(state)
            supplier = common.create_provider(public, fixture, slug, "openai", server.url, state.secret)
            create_offer(public, fixture, model, supplier, slug, purchase, "" if scenario == "legacy_quote" else "flat_total_v1")
            model_id = common.raw_id(model["id"])
            if scenario == "missing_retail":
                h.sql(pg, f"UPDATE supply_models SET employee_cache_write_flat_price=NULL WHERE id={model_id}")
            elif scenario == "missing_purchase":
                h.sql(pg, f"UPDATE supply_model_offers SET cache_write_flat_price=NULL WHERE model_id={model_id}")
            callback = common.callback_state(inner, "forward")
            request_id = str(uuid.uuid4())
            code, wire = request(gateway, fixture, slug, "openai_responses", False, request_id)
            if scenario.startswith("missing_"):
                h.check(code != 200 and not state.calls and h.sql_request(pg, request_id, "SELECT count(*) FROM supply_reservations WHERE request_id='{request_id}'") == "0", f"{scenario} dispatched without complete flat prices: HTTP {code}, {wire!r}")
            elif scenario == "legacy_quote":
                h.check(code == 200 and len(state.calls) == 1, "legacy quote request was not dispatched")
                assert_unknown_holds(pg, request_id)
            else:
                h.check(code == 200, f"zero price request failed: {code} {wire!r}")
                row = reservation(pg, request_id)
                assert_hold(row, callback.reserves[0][0]["input_bound"], Decimal(0), Decimal(0))
                assert_settlement(pg, request_id, 100, Decimal(0), Decimal(0))
            assert_financial_balances(pg)
            print(f"PASS: {scenario}", flush=True)
        slug = "flat-retry-root"
        model = create_model(public, fixture, slug, "openai_responses")
        primary = Provider("fixture-" + secrets.token_hex(16)); primary.mode = "reject"
        secondary = Provider("fixture-" + secrets.token_hex(16)); secondary.release.set()
        for state, suffix, price, weight in ((primary, "first", "3", 10), (secondary, "second", "5", 5)):
            server = h.ManagedServer(provider_handler(state)); servers.append(server); providers.append(state)
            supplier = common.create_provider(public, fixture, slug + "-" + suffix, "openai", server.url, state.secret)
            create_offer(public, fixture, model, supplier, slug + "-" + suffix, price, weight=weight)
        callback = common.callback_state(inner, "drop_first")
        request_id = str(uuid.uuid4())
        with ThreadPoolExecutor(max_workers=1) as pool:
            future = pool.submit(request, gateway, fixture, slug, "openai_responses", False, request_id)
            try:
                h.check(primary.entered.wait(10), "retry primary did not receive request")
                root = reservation(pg, request_id)
                assert_hold(root, callback.reserves[0][0]["input_bound"], Decimal(3), Decimal(4))
                assert_financial_balances(pg)
                h.sql(pg, f"UPDATE supply_models SET employee_cache_write_flat_price=99 WHERE id={common.raw_id(model['id'])}")
            finally:
                primary.release.set()
            code, wire = future.result(timeout=25)
        h.check(code == 200 and b"converted" in wire and len(primary.calls) == len(secondary.calls) == 1, f"retry did not reach fallback: {code} {wire!r}")
        h.check(len(callback.reserves) == 2 and len(callback.reports) == 2 and callback.reports[0] == callback.reports[1], "retry or Platform acknowledgement was duplicated")
        child = reservation(pg, request_id)
        h.check(child["attempt"] == 2 and child["root_reservation_id"] == root["id"] and Decimal(str(child["cache_write_flat_price"])) == 5 and Decimal(str(child["employee_cache_write_flat_price"])) == 4 and Decimal(str(child["employee_reserved_amount"])) <= Decimal(str(root["employee_reserved_amount"])), f"retry did not retain root retail hold: {root} {child}")
        h.check(h.sql_request(pg, request_id, "SELECT string_agg(status,',' ORDER BY attempt) FROM supply_reservations WHERE request_id='{request_id}'") == "released,settled", "retry did not release first reservation")
        assert_settlement(pg, request_id, 100, Decimal(5), Decimal(4))
        print("PASS: retry retained frozen root retail hold and ACK idempotency", flush=True)
        run_null_audit_cases(gateway, inner, public, pg, fixture)
        print("PASS: real flat cache-write routing and settlement", flush=True)
    finally:
        for provider in providers:
            provider.release.set()
        for server in reversed(servers):
            server.close()


if __name__ == "__main__":
    h.main(extra_cases=run_cases, run_baseline=False)
