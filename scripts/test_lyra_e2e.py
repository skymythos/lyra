#!/usr/bin/env python3
"""Verify Lyra through real Gateway, Engine, Platform, PostgreSQL, and Redis.

Only the supplier is simulated. All credentials and data belong to this fixture.
"""
from contextlib import ExitStack
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal
from http.server import BaseHTTPRequestHandler
import argparse
import http.client
import json
from pathlib import Path
import secrets
import re
import tempfile
import threading
import urllib.request
import uuid

import test_usage_settlement_e2e as fixture
from upgrade_lyra import migration_sql, TABLES

PROTOCOLS = ["openai_chat_completions", "openai_responses", "anthropic_messages"]
PATHS = ["/v1/chat/completions", "/v1/responses", "/v1/messages"]
SECOND_MODEL = "lyra-e2e-second"
OUTPUT_LIMITS = {fixture.MODEL_SLUG: 4096, SECOND_MODEL: 8192}
INCOMPLETE_INPUT = "Exercise the output token limit"
TOOL_NAME = "fixture_lookup"
TOOL_ID = "call_fixture"
TOOL_RESULT = "fixture-tool-result"


class Supplier(BaseHTTPRequestHandler):
    calls = []
    lock = threading.Lock()
    overrun = False
    pause_next = False
    paused = threading.Event()
    release = threading.Event()

    def log_message(self, *_):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        with self.lock:
            self.calls.append((self.path, body))
            pause = Supplier.pause_next
            Supplier.pause_next = False
        if pause:
            Supplier.paused.set()
            fixture.check(Supplier.release.wait(15), "paused supplier was not released")
        fixture.check(not any(k.lower().startswith(("x-gateway-", "x-lyra-")) for k in self.headers),
                      "supplier received internal trust headers")
        router = "Extract task features only" in json.dumps(body)
        text = json.dumps({"task_type": "general", "difficulty": "low", "continuity": "new_task",
                           "preferred_capabilities": ["general"], "uncertainty": "low"}) if router else "lyra answer"
        tool_turn = any(tool.get("name") == TOOL_NAME for tool in body.get("tools", []))
        followup = False
        if tool_turn:
            if self.path.endswith("/responses"):
                followup = any(item.get("type") == "function_call_output"
                               and item.get("call_id") == TOOL_ID and item.get("output") == TOOL_RESULT
                               for item in body["input"])
            else:
                followup = any(block.get("type") == "tool_result"
                               and block.get("tool_use_id") == TOOL_ID and block.get("content") == TOOL_RESULT
                               for message in body["messages"] if isinstance(message["content"], list)
                               for block in message["content"])
            if followup:
                text = TOOL_RESULT
        identity = "fixture_" + uuid.uuid4().hex
        usage = {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
        if self.path.endswith("/messages"):
            result = {"id": identity, "type": "message", "role": "assistant", "model": body["model"],
                      "content": [{"type": "text", "text": text}], "stop_reason": "end_turn",
                      "usage": {"input_tokens": 10, "output_tokens": 5}}
            events = [("message_start", {"type": "message_start", "message": {**result, "content": [], "stop_reason": None, "usage": {"input_tokens": 10, "output_tokens": 0}}}),
                      ("content_block_start", {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}}),
                      ("content_block_delta", {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": text}}),
                      ("content_block_stop", {"type": "content_block_stop", "index": 0}),
                      ("message_delta", {"type": "message_delta", "delta": {"stop_reason": "end_turn"}, "usage": {"output_tokens": 5}}),
                      ("message_stop", {"type": "message_stop"})]
        elif self.path.endswith("/responses"):
            incomplete = body.get("input") == INCOMPLETE_INPUT
            status = "incomplete" if incomplete else "completed"
            terminal = "response." + status
            item = {"id": "msg_" + identity, "type": "message", "role": "assistant", "status": status, "content": [{"type": "output_text", "text": text}]}
            result = {"id": identity, "object": "response", "model": body["model"], "status": status, "output": [item], "usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}}
            if incomplete:
                result["incomplete_details"] = {"reason": "max_output_tokens"}
            events = [("response.created", {"type": "response.created", "response": {**result, "output": [], "status": "in_progress"}}),
                      ("response.output_item.added", {"type": "response.output_item.added", "output_index": 0, "item": {**item, "content": [], "status": "in_progress"}}),
                      ("response.content_part.added", {"type": "response.content_part.added", "item_id": item["id"], "output_index": 0, "content_index": 0, "part": {"type": "output_text", "text": ""}}),
                      ("response.output_text.delta", {"type": "response.output_text.delta", "item_id": item["id"], "output_index": 0, "content_index": 0, "delta": text}),
                      ("response.output_item.done", {"type": "response.output_item.done", "output_index": 0, "item": item}),
                      (terminal, {"type": terminal, "response": result})]
        else:
            result = {"id": identity, "object": "chat.completion", "model": body["model"], "choices": [{"index": 0, "message": {"role": "assistant", "content": text}, "finish_reason": "stop"}], "usage": usage}
            events = [(None, {"id": identity, "object": "chat.completion.chunk", "model": body["model"], "choices": [{"index": 0, "delta": {"content": text}, "finish_reason": None}]}),
                      (None, {"id": identity, "object": "chat.completion.chunk", "model": body["model"], "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}], "usage": usage}),
                      (None, "[DONE]")]
        if tool_turn and not followup:
            result, events = tool_response(self.path, result, events)
        if body.get("stream"):
            raw = b"".join((("event: " + event + "\n") if event else "").encode() + b"data: " +
                           (value.encode() if isinstance(value, str) else json.dumps(value).encode()) + b"\n\n" for event, value in events)
        else:
            if self.overrun:
                result["usage"] = {"prompt_tokens": 1000000, "completion_tokens": 1000000, "total_tokens": 2000000}
            raw = json.dumps(result).encode()
        self.send_response(200)
        self.send_header("X-Request-ID", str(uuid.uuid4()))
        self.send_header("Content-Type", "text/event-stream" if body.get("stream") else "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        try:
            self.wfile.write(raw)
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True


def tool_response(path, result, events):
    if path.endswith("/responses"):
        call = {"type": "function_call", "id": "fc_fixture", "call_id": TOOL_ID,
                "name": TOOL_NAME, "arguments": "{}", "status": "completed"}
        result["output"] = [call]
        return result, [events[0],
                        ("response.output_item.added", {"type": "response.output_item.added", "output_index": 0,
                                                        "item": {**call, "status": "in_progress", "arguments": ""}}),
                        ("response.function_call_arguments.delta", {"type": "response.function_call_arguments.delta",
                                                                    "item_id": call["id"], "output_index": 0, "delta": "{}"}),
                        ("response.output_item.done", {"type": "response.output_item.done", "output_index": 0, "item": call}),
                        ("response.completed", {"type": "response.completed", "response": result})]
    call = {"type": "tool_use", "id": TOOL_ID, "name": TOOL_NAME, "input": {}}
    result.update(content=[call], stop_reason="tool_use")
    return result, [events[0],
                    ("content_block_start", {"type": "content_block_start", "index": 0, "content_block": call}),
                    ("content_block_delta", {"type": "content_block_delta", "index": 0,
                                             "delta": {"type": "input_json_delta", "partial_json": "{}"}}),
                    events[3],
                    ("message_delta", {"type": "message_delta", "delta": {"stop_reason": "tool_use"},
                                       "usage": {"output_tokens": 5}}), events[-1]]


class Callback(BaseHTTPRequestHandler):
    target_port = 0
    summaries = []
    def log_message(self, *_):
        pass
    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        if self.path == fixture.USAGE_PATH:
            report = json.loads(raw)
            self.summaries.append({k: report.get(k) for k in ("supply_reservation_id", "model", "status", "lyra_execution_id", "token_detail")})
        conn = http.client.HTTPConnection("127.0.0.1", self.target_port, timeout=15)
        headers = {k: self.headers[k] for k in ("Authorization", "Content-Type", "X-Platform-Authorization") if k in self.headers}
        try:
            conn.request("POST", self.path, raw, headers)
            response = conn.getresponse()
            status, body = response.status, response.read()
        finally:
            conn.close()
        if status >= 400:
            print("Callback rejection:", self.path, status, body.decode(), flush=True)
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def make_offer(public, admin, model, provider, offer_id=None, protocols=PROTOCOLS):
    fixture.api(public, "/api/v1/supply/model-offers/upsert", {
        **({"id": offer_id} if offer_id else {}), "model_id": model["id"], "provider_id": provider["id"],
        "upstream_model": "supplier-" + model["slug"], "input_price": "1", "output_price": "2",
        "cached_input_price": "0.5", "weight": 1, "protocols": protocols,
        "max_input_tokens": 128000, "max_output_tokens": OUTPUT_LIMITS[model["slug"]], "enabled": True,
    }, admin)


def provision(public, upstream):
    data = fixture.provision(public, upstream)
    admin = data["admin_token"]
    fixture.api(public, "/api/v1/supply/providers/upsert", {"id": data["provider"]["id"],
        "name": "Fixture provider", "slug": "fixture-provider", "api_key": "fixture-" + secrets.token_hex(16),
        "base_urls": {"openai": upstream, "anthropic": upstream}, "enabled": True}, admin)
    first = fixture.api(public, "/api/v1/supply/models", token=admin)["items"][0]
    make_offer(public, admin, first, data["provider"], first["offers"][0]["id"])
    fixture.api(public, "/api/v1/supply/models/upsert", {"slug": SECOND_MODEL, "display_name": "Second Lyra member", "employee_input_price": "3", "employee_output_price": "5", "employee_cached_input_price": "1"}, admin)
    second = next(m for m in fixture.api(public, "/api/v1/supply/models", token=admin)["items"] if m["slug"] == SECOND_MODEL)
    make_offer(public, admin, second, data["provider"])
    compositions = {p: {"candidate_models": [first["slug"] if i != 1 else second["slug"]], "synthesizer_model": second["slug"] if i != 1 else first["slug"]} for i, p in enumerate(PROTOCOLS)}
    for mode in ["composition", "auto"]:
        fixture.api(public, "/api/v1/lyra/models/upsert", {"slug": "team" if mode == "composition" else "auto", "name": "Team" if mode == "composition" else "Auto", "description": "Isolated full stack fixture", "mode": mode, "enabled": True, "api_protocols": PROTOCOLS,
            **({"protocol_compositions": compositions} if mode == "composition" else {"router_models": {p: first["slug"] for p in PROTOCOLS}})}, admin)
    return data


def call_wire(gateway, secret, path, body, headers=None):
    req = urllib.request.Request(gateway + path, data=json.dumps(body).encode(), headers={
        "Authorization": "Bearer " + secret, "Content-Type": "application/json", **(headers or {}),
    })
    try:
        with urllib.request.urlopen(req, timeout=30) as response:
            return response.status, response.headers, response.read()
    except urllib.error.HTTPError as error:
        return error.code, error.headers, error.read()


def call(gateway, secret, model, path, stream):
    body = {"model": model, "stream": stream}
    body.update({"input": "Explain why this works", "max_output_tokens": 100} if path == "/v1/responses" else {"messages": [{"role": "user", "content": "Explain why this works"}], "max_tokens": 100})
    request_id = str(uuid.uuid4())
    status, _, raw = call_wire(gateway, secret, path, body, {"X-Request-ID": request_id})
    fixture.check(status == 200 and b"lyra answer" in raw, f"{model} {path} stream={stream} HTTP {status}: {raw.decode()}")
    if stream:
        terminal = b"[DONE]" if path.endswith("completions") else b"response.completed" if path.endswith("responses") else b"message_stop"
        fixture.check(terminal in raw, "stream is missing a success terminal event")
    return request_id


def assert_execution(pg, parent, expected_calls=2):
    fixture.wait_until(lambda: fixture.sql(pg, "SELECT count(*) FROM lyra_execution_reports WHERE parent_request_id='" + parent + "'") == "1", "durable Lyra execution report", timeout=15)
    row = fixture.sql(pg, "SELECT count(*), COALESCE(sum(cost_usd),0)::text, bool_and(settled)::text FROM usage_records WHERE lyra_parent_request_id='" + parent + "'")
    count, cost, settled = row.split("|")
    fixture.check(int(count) == expected_calls and Decimal(cost) == Decimal(count) * Decimal("0.000055") and settled == "true", f"member usage was lost, duplicated, or unsettled: {row}")
    fixture.check(fixture.sql(pg, "SELECT count(*) FROM usage_records WHERE request_id='" + parent + "'") == "0", "outer execution was billed a second time")
    return count


def call_chat(public, token, model, pg):
    parent = str(uuid.uuid4())
    req = urllib.request.Request(public + "/api/v1/chat/message/send", data=json.dumps({"content": "Explain why this works", "model_slug": model}).encode(), headers={"Authorization": "Bearer " + token, "Content-Type": "application/json", "X-Request-ID": parent})
    with urllib.request.urlopen(req, timeout=30) as response:
        raw = response.read()
    fixture.check(b"lyra answer" in raw and b"event: error" not in raw and b"event: done" in raw, f"console Chat failed: {raw.decode()}")
    count = assert_execution(pg, parent, 1 if model == "lyra/auto" else 2)
    print(f"PASS: console Chat {model} ({count} settled member calls)", flush=True)


def gateway_models(gateway, secret):
    status, body = fixture.http_json(gateway, "/v1/models", token=secret)
    fixture.check(status == 200 and isinstance(body.get("data"), list), "Gateway model discovery failed")
    return {model["id"] for model in body["data"]}


def assert_running_grant_revoked(public, gateway, pg, data, change):
    parent = str(uuid.uuid4())
    before = len(Supplier.calls)
    Supplier.paused.clear()
    Supplier.release.clear()
    Supplier.pause_next = True
    with ThreadPoolExecutor(max_workers=1) as pool:
        result = pool.submit(fixture.http_json, gateway, "/v1/chat/completions", {"model": "lyra/team", "messages": [{"role": "user", "content": "pause before synthesis"}], "max_tokens": 100}, data["secret"], parent, 30)
        try:
            fixture.check(Supplier.paused.wait(10), "execution never reached its first provider call")
            change()
        finally:
            Supplier.release.set()
        status, _ = result.result(timeout=20)
    fixture.check(status >= 400, "revoked running execution returned success")
    fixture.wait_until(lambda: fixture.sql(pg, "SELECT count(*) FROM lyra_execution_reports WHERE parent_request_id='" + parent + "'") == "1", "revoked execution report")
    fixture.check(len(Supplier.calls) == before + 1, "revoked grant reached another provider")
    fixture.check(fixture.sql(pg, "SELECT count(*) FROM usage_records WHERE lyra_parent_request_id='" + parent + "'") == "1", "revoked attempt created additional usage")


def assert_protocol_boundaries(gateway, pg, secret):
    before = len(Supplier.calls)
    body = {"model": "lyra/team", "input": "hello", "max_output_tokens": 100}
    tool = {"type": "web_search"}
    for stream in (False, True):
        status, headers, raw = call_wire(gateway, secret, "/v1/responses", {**body, "tools": [tool], "stream": stream})
        fixture.check(status == 400 and headers.get_content_type() == "application/json"
                      and json.loads(raw)["error"]["code"] == "lyra_input_unsupported",
                      f"hosted tool request returned HTTP {status}: {raw!r}")
        for cap in ("0", "0.10", None):
            status, _, raw = call_wire(gateway, secret, "/v1/responses", {
                **body, "lyra": {"hard_cost_cap_usd": cap}, "stream": stream,
            })
            fixture.check(status == 400 and json.loads(raw)["error"]["code"] == "lyra_cost_cap_unsupported",
                          f"unenforced cost cap returned HTTP {status}: {raw!r}")
    fixture.check(len(Supplier.calls) == before, "rejected requests reached the supplier")

    for name in ("X-Request-ID", "Idempotency-Key"):
        trace_id = f"trace-{name.lower()}-fixture"
        status, headers, raw = call_wire(gateway, secret, "/v1/responses", body, {name: trace_id})
        fixture.check(status == 200 and headers.get("x-request-id") == trace_id, f"opaque request ID failed: {raw!r}")
        execution_id = str(uuid.UUID(json.loads(raw)["lyra"]["execution_id"]))
        parent = fixture.sql(pg, f"SELECT parent_request_id::text FROM lyra_execution_reports WHERE execution_id='{execution_id}'")
        assert_execution(pg, str(uuid.UUID(parent)))

    for stream in (False, True):
        parent = str(uuid.uuid4())
        status, headers, raw = call_wire(gateway, secret, "/v1/responses", {
            **body, "model": "lyra/auto", "input": INCOMPLETE_INPUT, "max_output_tokens": 16, "stream": stream,
        }, {"X-Request-ID": parent})
        fixture.check(status == 200, f"truncated response failed: {raw!r}")
        if stream:
            fixture.check(headers.get_content_type() == "text/event-stream", "missing SSE content type")
            frames = [
                json.loads(line[6:]) for line in raw.splitlines() if line.startswith(b"data: ")
            ]
            types = [frame["type"] for frame in frames]
            fixture.check(types[-1:] == ["response.incomplete"]
                          and types.count("response.incomplete") == 1
                          and not {"response.completed", "response.failed", "error"}.intersection(types),
                          f"truncated stream has conflicting terminal events: {types}")
            sequences = [frame["sequence_number"] for frame in frames]
            fixture.check(sequences == list(range(len(frames))), f"invalid Responses event sequence: {sequences}")
            response = frames[-1]["response"]
        else:
            response = json.loads(raw)
        fixture.check(response["status"] == "incomplete"
                      and response["incomplete_details"]["reason"] == "max_output_tokens"
                      and response["usage"]["output_tokens"] == 5,
                      f"truncated response lost reason or usage: {response}")
        assert_execution(pg, parent, 1)
    print("PASS: stream admission, unsupported cap, opaque trace IDs, and Responses truncation", flush=True)


def assert_composition_tool_roundtrips(gateway, pg, secret):
    schema = {"type": "object", "properties": {}}
    for path, session_header in [("/v1/responses", "Session-ID"), ("/v1/messages", "X-Claude-Code-Session-ID")]:
        responses = path.endswith("/responses")
        tool = {"type": "function", "name": TOOL_NAME, "parameters": schema}
        if responses:
            body = {"tools": [tool, {"type": "namespace", "name": "fixture", "tools": [{**tool, "name": "nested"}]}],
                    "input": [{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "Look up the code"}]}]}
        else:
            body = {"tools": [{"name": TOOL_NAME, "input_schema": schema}], "max_tokens": 100,
                    "messages": [{"role": "user", "content": "Look up the code"}]}
        for stream in (False, True):
            headers = {session_header: str(uuid.uuid4()), "X-Request-ID": str(uuid.uuid4())}
            request = {**body, "model": "lyra/team", "stream": stream}
            if responses and stream:
                request["max_output_tokens"] = 3072
            before = len(Supplier.calls)
            status, _, raw = call_wire(gateway, secret, path, request, headers)
            fixture.check(status == 200, f"native tool request failed: {raw!r}")
            assert_execution(pg, headers["X-Request-ID"], 2)
            members = [member for _, member in Supplier.calls[before:]]
            fixture.check(len(members) == 2 and not members[0].get("tools") and members[1]["tools"] == body["tools"],
                          "candidate received native tools or the synthesizer lost tool declarations")
            requested = request.get("max_output_tokens" if responses else "max_tokens")
            for upstream_path, member in Supplier.calls[before:]:
                slug = member["model"].removeprefix("supplier-")
                expected = requested if requested is not None else OUTPUT_LIMITS[slug]
                actual = member.get("max_output_tokens" if upstream_path.endswith("/responses") else "max_tokens")
                fixture.check(actual == expected, f"{slug} received output limit {actual}, expected {expected}")
            synth = members[1]["model"]
            if stream:
                frames = [json.loads(line[6:]) for line in raw.splitlines() if line.startswith(b"data: ")]
                types = [frame["type"] for frame in frames]
                terminal = "response.completed" if responses else "message_stop"
                fixture.check(types[-1] == terminal and types.count(terminal) == 1 and "error" not in types,
                              f"tool stream ended incorrectly: {types}")
                call = frames[-1]["response"]["output"][0] if responses else next(
                    frame["content_block"] for frame in frames if frame["type"] == "content_block_start")
            else:
                call = json.loads(raw)["output" if responses else "content"][0]
            fixture.check(call["name"] == TOOL_NAME and call["call_id" if responses else "id"] == TOOL_ID,
                          f"tool call ID or name changed: {call}")
            if responses:
                request["input"] = body["input"] + [call, {"type": "function_call_output", "call_id": TOOL_ID, "output": TOOL_RESULT}]
            else:
                request["messages"] = body["messages"] + [{"role": "assistant", "content": [call]},
                    {"role": "user", "content": [{"type": "tool_result", "tool_use_id": TOOL_ID, "content": TOOL_RESULT}]}]
            before = len(Supplier.calls)
            headers["X-Request-ID"] = str(uuid.uuid4())
            status, _, raw = call_wire(gateway, secret, path, request, {**headers, session_header: str(uuid.uuid4())})
            fixture.check(status == 409 and len(Supplier.calls) == before, "tool continuation accepted a different session")
            headers["X-Request-ID"] = str(uuid.uuid4())
            status, _, raw = call_wire(gateway, secret, path, request, headers)
            fixture.check(status == 200 and TOOL_RESULT.encode() in raw, f"tool continuation lost the result: {raw!r}")
            assert_execution(pg, headers["X-Request-ID"], 1)
            fixture.check(len(Supplier.calls) == before + 1 and Supplier.calls[-1][1]["model"] == synth,
                          "tool continuation did not stay with the original synthesizer")
    print("PASS: Messages and Responses tool round trips in JSON and SSE", flush=True)


def assert_auto_protocol_change(public, gateway, pg, data, second):
    admin, secret = data["admin_token"], data["secret"]
    offer_id = second["offers"][0]["id"]
    make_offer(public, admin, second, data["provider"], offer_id, ["openai_responses"])
    try:
        def messages_withdrawn():
            status, result = fixture.http_json(gateway, "/v1/models", token=secret)
            return status == 200 and any(model["id"] == SECOND_MODEL and not model["capabilities"]["anthropic_messages"]
                                         for model in result["data"])
        fixture.wait_until(messages_withdrawn, "candidate protocol withdrawal")
        before = len(Supplier.calls)
        parent = call(gateway, secret, "lyra/auto", "/v1/messages", False)
        assert_execution(pg, parent, 1)
        fixture.check(all(body["model"] != "supplier-" + SECOND_MODEL for _, body in Supplier.calls[before:]),
                      "Auto called the candidate whose Messages offer was withdrawn")
        parent = call(gateway, secret, "lyra/auto", "/v1/responses", False)
        assert_execution(pg, parent, 1)
    finally:
        make_offer(public, admin, second, data["provider"], offer_id)
    print("PASS: Auto drops a single withdrawn protocol and keeps healthy candidates", flush=True)


def run_cases(public, inner, gateway, pg, data, callback_token):
    status, models = fixture.http_json(gateway, "/v1/models", token=data["secret"])
    fixture.check(status == 200 and {"lyra/team", "lyra/auto"} <= {m["id"] for m in models["data"]}, "authorized Lyra models are absent")
    status, denied = fixture.http_json(public, "/api/v1/lyra/models/status", {"slug": "team", "enabled": False}, data["member_token"])
    fixture.check(status == 200 and denied.get("code") == 40301, "member can mutate Lyra configuration")
    fixture.check(fixture.api(public, "/api/v1/lyra/models/detail?slug=team", token=data["admin_token"])["model"]["enabled"], "rejected mutation changed the model")
    for model in ["lyra/team", "lyra/auto"]:
        for path in PATHS:
            for stream in [False, True]:
                parent = call(gateway, data["secret"], model, path, stream)
                count = assert_execution(pg, parent, 1 if model == "lyra/auto" else 2)
                print(f"PASS: {model} {path} {'SSE' if stream else 'JSON'} ({count} settled member calls)", flush=True)
    for model in ["lyra/team", "lyra/auto"]:
        call_chat(public, data["member_token"], model, pg)
    reports = fixture.api(public, "/api/v1/lyra/executions", token=data["member_token"])
    fixture.check(reports["total"] == 14 and len(reports["items"]) == 14, "member execution history is incomplete")
    page = fixture.api(public, "/api/v1/lyra/executions?page=2&page_size=5", token=data["member_token"])
    fixture.check(page["total"] == 14 and len(page["items"]) == 5 and page["items"][0]["execution_id"] == reports["items"][5]["execution_id"], "execution history pagination lost its scope or offset")
    sample = reports["items"][0]
    detail = fixture.api(public, "/api/v1/lyra/executions/detail?execution_id=" + sample["execution_id"], token=data["member_token"])["execution"]
    fixture.check(Decimal(detail["cost_usd"]) > 0, "execution detail has no linked member cost")
    report = detail.get("report_json")
    if isinstance(report, str):
        report = json.loads(report)
    fixture.check(isinstance(report, dict), "execution detail has no report payload")
    before = fixture.sql(pg, "SELECT COALESCE(sum(cost_usd),0)::text FROM usage_records")
    with ThreadPoolExecutor(max_workers=4) as pool:
        replays = list(pool.map(lambda _: fixture.http_json(inner, "/inner/api/v1/gateway/lyra/executions", report, callback_token), range(8)))
    fixture.check(all(status == 200 for status, _ in replays), "identical concurrent execution report replay was rejected")
    conflict = {**report, "status": "failed" if report["status"] != "failed" else "completed"}
    status, _ = fixture.http_json(inner, "/inner/api/v1/gateway/lyra/executions", conflict, callback_token)
    fixture.check(status == 409, "conflicting execution report replay was accepted")
    fixture.check(fixture.sql(pg, "SELECT COALESCE(sum(cost_usd),0)::text FROM usage_records") == before, "execution report replay changed billing")
    stranger = {"email": "other-" + secrets.token_hex(8) + "@example.invalid", "password": secrets.token_urlsafe(24) + "aA1!", "name": "Other member"}
    fixture.api(public, "/api/v1/member/create", stranger, data["admin_token"])
    stranger_token = fixture.api(public, "/api/v1/auth/login", stranger)["access_token"]
    other = fixture.api(public, "/api/v1/lyra/executions", token=stranger_token)
    fixture.check(other["total"] == 0 and not other["items"], "member can list another member's executions")
    status, other = fixture.http_json(public, "/api/v1/lyra/executions/detail?execution_id=" + sample["execution_id"], token=stranger_token)
    fixture.check(status == 200 and other.get("code") != 0 and not other.get("data"), "member can read another member's execution detail")
    assert_running_grant_revoked(public, gateway, pg, data, lambda: fixture.api(public, "/api/v1/lyra/models/status", {"slug": "team", "enabled": False}, data["admin_token"]))
    fixture.api(public, "/api/v1/lyra/models/status", {"slug": "team", "enabled": True}, data["admin_token"])
    definition = fixture.api(public, "/api/v1/lyra/models/detail?slug=team", token=data["admin_token"])["model"]
    assert_running_grant_revoked(public, gateway, pg, data, lambda: fixture.api(public, "/api/v1/lyra/models/upsert", {**definition, "name": "Revised Team"}, data["admin_token"]))
    print("PASS: active grants stop before another provider call after individual model disable or revision", flush=True)
    fixture.api(public, "/api/v1/lyra/models/status", {"slug": "team", "enabled": False}, data["admin_token"])
    def disabled():
        status, body = fixture.http_json(gateway, "/v1/models", token=data["secret"])
        return status == 200 and "lyra/team" not in {m["id"] for m in body["data"]}
    fixture.wait_until(disabled, "Lyra disable invalidation")
    fixture.api(public, "/api/v1/lyra/models/status", {"slug": "team", "enabled": True}, data["admin_token"])
    fixture.wait_until(lambda: "lyra/team" in gateway_models(gateway, data["secret"]), "Lyra enable invalidation")
    assert_protocol_boundaries(gateway, pg, data["secret"])
    assert_composition_tool_roundtrips(gateway, pg, data["secret"])
    models = fixture.api(public, "/api/v1/supply/models", token=data["admin_token"])["items"]
    assert_auto_protocol_change(public, gateway, pg, data, next(model for model in models if model["slug"] == SECOND_MODEL))
    offers = [offer for model in models for offer in model["offers"]]
    calls_before = len(Supplier.calls)
    for offer in offers:
        fixture.api(public, "/api/v1/supply/model-offers/status", {"id": offer["id"], "enabled": False}, data["admin_token"])
    fixture.wait_until(lambda: not any(model.startswith("lyra/") for model in gateway_models(gateway, data["secret"])), "supply change invalidation")
    status, _ = fixture.http_json(gateway, "/v1/chat/completions", {"model": "lyra/team", "messages": [{"role": "user", "content": "unavailable"}], "max_tokens": 100}, data["secret"])
    fixture.check(status >= 400 and len(Supplier.calls) == calls_before, "unavailable supply still reached the provider")
    for offer in offers:
        fixture.api(public, "/api/v1/supply/model-offers/status", {"id": offer["id"], "enabled": True}, data["admin_token"])
    fixture.wait_until(lambda: "lyra/team" in gateway_models(gateway, data["secret"]), "supply restore invalidation")
    financial_sql = "SELECT json_build_object('spent',(SELECT sum(spent_amount)::text FROM spend_budget_buckets),'settles',(SELECT count(*) FROM supply_ledger WHERE kind='settle'),'billed',(SELECT COALESCE(sum(cost_usd),0)::text FROM usage_records WHERE settled))::text"
    before = fixture.sql(pg, financial_sql)
    parent = str(uuid.uuid4())
    Supplier.overrun = True
    try:
        fixture.http_json(gateway, "/v1/chat/completions", {"model": "lyra/team", "messages": [{"role": "user", "content": "short question"}], "max_tokens": 100}, data["secret"], request_id=parent, timeout=30)
        fixture.wait_until(lambda: int(fixture.sql(pg, "SELECT count(*) FROM usage_records WHERE lyra_parent_request_id='" + parent + "'")) > 0, "overrun usage persisted")
        row = fixture.sql(pg, "SELECT bool_and(NOT settled AND billing_status='unavailable' AND billing_failure_reason='supply_outcome_unconfirmed')::text FROM usage_records WHERE lyra_parent_request_id='" + parent + "'")
        fixture.check(row == "true", "Lyra overrun was incorrectly treated as settled: " + row)
        fixture.check(fixture.sql(pg, "SELECT bool_and(s.status='unknown' AND s.outcome='overrun')::text FROM supply_reservations s JOIN usage_records u ON u.api_key_id=s.api_key_id AND u.request_id=s.request_id WHERE u.lyra_parent_request_id='" + parent + "'") == "true", "overrun did not retain unknown supply reservations")
        fixture.check(fixture.sql(pg, financial_sql) == before, "Lyra overrun bypassed funds protection")
    finally:
        Supplier.overrun = False
    print("PASS: configuration authorization, execution pagination/isolation, report replay/conflict, no duplicate billing, model/supply invalidation, overrun protection", flush=True)


def orchestration_configs(config_dir, layout, gateway, inner, callback_url,
                          internal_port, engine_port):
    gateway["gateway"]["delegation_key_file"] = fixture.write_secret(
        config_dir, "delegation", secrets.token_hex(32)
    )
    engine = {
        "catalog_token_file": "secrets/internal-api",
        "report_token_file": "secrets/gateway-callback",
        "report_url": callback_url + "/inner/api/v1/gateway/lyra/executions",
        "report_dir": "reports",
    }
    engine_file = None
    if layout == "all":
        gateway.update(mode="all", engine=engine)
    else:
        tokens = {
            "engine_token_file": fixture.write_secret(config_dir, "engine-token", secrets.token_hex(32)),
            "gateway_token_file": fixture.write_secret(config_dir, "gateway-token", secrets.token_hex(32)),
        }
        internal_address = f"127.0.0.1:{internal_port}"
        engine_address = f"127.0.0.1:{engine_port}"
        gateway["remote"] = {
            **tokens,
            "engine_url": f"http://{engine_address}",
            "callback_listen": internal_address,
        }
        engine["listen"] = engine_address
        engine_file = fixture.write_config(config_dir, "engine.yaml", {
            "version": 1,
            "mode": "lyra-engine",
            "redis": gateway["redis"],
            "control_plane": {"base_url": inner},
            "engine": engine,
            "remote": {**tokens, "gateway_url": f"http://{internal_address}"},
        })
    return fixture.write_config(config_dir, "gateway.yaml", gateway), engine_file


def run_layout(layout):
    go_binary, gateway_binary = fixture.fixture_binaries()
    Supplier.calls.clear()
    Callback.summaries.clear()
    identity = uuid.uuid4().hex[:12]
    pg, redis = "lyra-e2e-pg-" + identity, "lyra-e2e-redis-" + identity
    containers, processes, servers, logs = [], [], [], []
    failed = True
    with ExitStack() as stack:
        directory = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="lyra-e2e-")))
        config = directory / "configs"
        try:
            fixture.docker("run", "--rm", "-d", "--name", pg, "-e", "POSTGRES_USER=" + fixture.PG_USER, "-e", "POSTGRES_DB=" + fixture.PG_DATABASE, "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "-p", "127.0.0.1::5432", fixture.PG_IMAGE)
            containers.append(pg)
            fixture.docker("run", "--rm", "-d", "--name", redis, "-p", "127.0.0.1::6379", fixture.REDIS_IMAGE)
            containers.append(redis)
            pg_port, redis_port = fixture.container_port(pg, 5432), fixture.container_port(redis, 6379)
            fixture.wait_until(lambda: fixture.docker("exec", pg, "pg_isready", "-h", "127.0.0.1", "-U", fixture.PG_USER) != "", "PostgreSQL")
            fixture.wait_until(lambda: fixture.docker("exec", redis, "redis-cli", "PING") == "PONG", "Redis")
            canonical = fixture.SCHEMA.read_text()
            legacy = canonical
            for table in TABLES:
                legacy = re.sub(r"CREATE TABLE IF NOT EXISTS " + table + r" \([\s\S]*?\n\);", "", legacy)
            legacy = re.sub(r"(?m)^  lyra_(?:execution_id|parent_request_id)\s+[^\n]+\n", "", legacy)
            legacy = re.sub(r"CREATE INDEX IF NOT EXISTS (?:idx_lyra_[a-z_]+|idx_ur_lyra_execution)\s+[\s\S]*?;", "", legacy)
            fixture.docker("exec", "-i", pg, "psql", "-U", fixture.PG_USER, "-d", fixture.PG_DATABASE, "-v", "ON_ERROR_STOP=1", input_bytes=legacy.encode())
            fixture.sql(pg, "INSERT INTO system_configs(config_key,value) VALUES ('lyra-upgrade-fixture','{\"keep\":true}')")
            for _ in range(2):
                fixture.docker("exec", "-i", pg, "psql", "-U", fixture.PG_USER, "-d", fixture.PG_DATABASE, "-v", "ON_ERROR_STOP=1", input_bytes=migration_sql().encode())
            fixture.check(fixture.sql(pg, "SELECT value->>'keep' FROM system_configs WHERE config_key='lyra-upgrade-fixture'") == "true", "Lyra upgrade changed existing configuration")
            print("PASS: additive upgrade of legacy schema twice preserves existing configuration", flush=True)
            public_port, inner_port, gateway_port = [fixture.reserve_port(stack) for _ in range(3)]
            internal_port, engine_port = (fixture.reserve_port(stack), fixture.reserve_port(stack)) if layout == "split" else (None, None)
            public, inner, gateway = [f"http://127.0.0.1:{port}" for port in
                                      (public_port, inner_port, gateway_port)]
            callback = secrets.token_hex(32)
            platform_file = fixture.platform_config(
                config, public_port, inner_port, gateway, pg_port, redis_port, callback
            )

            def start(name, binary, cfg):
                log = stack.enter_context(tempfile.TemporaryFile(mode="w+"))
                logs.append((name, log))
                processes.append(fixture.process(binary, directory, log, cfg))

            start("platform", go_binary, platform_file)
            fixture.wait_until(lambda: fixture.healthy(public), "Platform")
            upstream = fixture.ManagedServer(Supplier)
            servers.append(upstream)
            data = provision(public, upstream.url)
            Callback.target_port = inner_port
            callback_proxy = fixture.ManagedServer(Callback)
            servers.append(callback_proxy)
            gateway_settings = fixture.gateway_config(
                gateway_port, redis_port, inner, "lyra-e2e-" + identity,
                callback_proxy.url + fixture.USAGE_PATH,
            )
            gateway_file, engine_file = orchestration_configs(
                config, layout, gateway_settings, inner, callback_proxy.url, internal_port, engine_port
            )
            start("gateway", gateway_binary, gateway_file)
            if engine_file is not None:
                start("engine", gateway_binary, engine_file)
                engine = f"http://127.0.0.1:{engine_port}"
                fixture.wait_until(lambda: urllib.request.urlopen(engine + "/ready", timeout=1).status == 200, "Engine")
            fixture.wait_until(lambda: urllib.request.urlopen(gateway + "/ready", timeout=1).status == 200, "Gateway")
            run_cases(public, inner, gateway, pg, data, callback)
            failed = False
        finally:
            for proc in reversed(processes):
                fixture.stop_process(proc)
            for server in reversed(servers):
                server.close()
            if failed and Callback.summaries:
                print("Supplier diagnostics:", [(path, body.get("stream"), body.get("model")) for path, body in Supplier.calls[-3:]])
                print("Usage diagnostics:", json.dumps(Callback.summaries[-2:]))
                print("Billing diagnostics:", fixture.sql(pg, "SELECT json_agg(json_build_object('model',model,'billing_status',billing_status,'billing_failure_reason',billing_failure_reason,'settled',settled)) FROM usage_records"))
            for name in reversed(containers):
                fixture.docker("rm", "-f", name)
            if failed:
                for name, log in logs:
                    log.seek(0)
                    lines = log.read().splitlines()[-12:]
                    print(f"{name} diagnostic tail:")
                    for line in lines:
                        print(line)
    print(f"PASS: complete Lyra product fixture ({layout}); no real supplier calls or existing data used")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--layout", choices=("all", "split", "both"), default="both")
    layout = parser.parse_args().layout
    for selected in ("all", "split") if layout == "both" else (layout,):
        run_layout(selected)


if __name__ == "__main__":
    main()
