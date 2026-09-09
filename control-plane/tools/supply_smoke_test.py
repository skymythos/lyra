#!/usr/bin/env python3
"""Verify supply APIs and durable settlement against an isolated local fixture.

The fixture substitutes registration email delivery and provider usage facts.
It never sends credentials or inference requests to a real upstream provider.
"""
import hashlib
import json
import os
import secrets
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from datetime import datetime, timezone
from decimal import Decimal

BASE = os.environ['SUPPLY_SMOKE_BASE_URL'].rstrip('/')
INNER = os.environ['SUPPLY_SMOKE_INNER_URL'].rstrip('/')
PG = os.environ['SUPPLY_SMOKE_PG_CONTAINER']
REDIS = os.environ['SUPPLY_SMOKE_REDIS_CONTAINER']
GATEWAY_TOKEN = os.environ['SUPPLY_SMOKE_GATEWAY_TOKEN']
for endpoint in (BASE, INNER):
    if urllib.parse.urlparse(endpoint).hostname not in {'localhost', '127.0.0.1', '::1'}:
        raise SystemExit('Only isolated loopback fixtures are supported')


def call(path, data=None, token=None, inner=False):
    headers = {'Content-Type': 'application/json'}
    if token:
        headers['Authorization'] = 'Bearer ' + token
    request = urllib.request.Request((INNER if inner else BASE) + path,
        data=None if data is None else json.dumps(data).encode(), headers=headers)
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as error:
        try:
            return error.code, json.load(error)
        except ValueError:
            return error.code, {}


def success(path, data=None, token=None, inner=False):
    status, body = call(path, data, token, inner)
    assert status == 200 and body.get('code', 0) == 0, (path, status, body.get('code'), body.get('message'))
    if inner and path.endswith('/usage/report'):
        assert body.get('recorded') is True, (path, status, body.get('error'))
    return body.get('data', body)


def register():
    email = 'supply-' + secrets.token_hex(8) + '@example.invalid'
    password = secrets.token_urlsafe(24) + 'aA1!'
    code = str(secrets.randbelow(900000) + 100000)
    tag = hashlib.sha256(('register\0' + email).encode()).hexdigest()[:32]
    subprocess.run(['docker', 'exec', REDIS, 'redis-cli', 'SET', 'emailcode:{' + tag + '}:code', code, 'EX', '60'], stdout=subprocess.DEVNULL, check=True)
    data = success('/api/v1/auth/register', {'email': email, 'password': password, 'name': 'Supply fixture', 'code': code, 'agree_terms': True, 'locale': 'en-US', 'timezone': 'UTC'})
    return data['access_token']


def sql(statement):
    return subprocess.check_output(['docker', 'exec', PG, 'psql', '-U', 'controlplane', '-d', 'controlplane', '-At', '-c', statement], text=True).strip()


def main():
    token = register()
    workspace = success('/api/v1/workspace/list', token=token)['items'][0]
    wid = str(workspace['id'])
    raw_wid = int(wid.split('_', 1)[1], 36) if wid.startswith('ws_') else int(wid)
    other_token = register()
    status, body = call('/api/v1/workspace/providers?workspace_id=' + wid, token=other_token)
    assert status in (200, 400, 403) and body.get('code') in (40301, 40302), (status, body.get('code'))
    providers = []
    for name in ('First', 'Second'):
        success('/api/v1/workspace/providers/upsert', {'workspace_id': wid, 'name': name, 'protocol': 'openai', 'base_url': 'https://1.1.1.1', 'api_key': 'fixture-' + secrets.token_hex(16), 'enabled': True}, token)
    providers = success('/api/v1/workspace/providers?workspace_id=' + wid, token=token)['items']
    assert len(providers) == 2
    providers.sort(key=lambda p: p['name'])
    for provider in providers:
        assert provider['api_key_configured'] and not provider.get('api_key')
        assert isinstance(provider['id'], str), 'Public IDs must preserve integer precision'
        amount = '0.001' if provider['name'] == 'First' else '1'
        credit = {'workspace_id': wid, 'provider_id': provider['id'], 'amount': amount, 'idempotency_key': str(uuid.uuid4())}
        success('/api/v1/workspace/providers/credit', credit, token)
        success('/api/v1/workspace/providers/credit', credit, token)
    slug = 'supply-' + secrets.token_hex(4)
    success('/api/v1/workspace/models/upsert', {'workspace_id': wid, 'slug': slug, 'display_name': 'Supply fixture model'}, token)
    model = success('/api/v1/workspace/models?workspace_id=' + wid, token=token)['items'][0]
    for priority, provider in enumerate(providers):
        success('/api/v1/workspace/model-offers/upsert', {'workspace_id': wid, 'model_id': model['id'], 'provider_id': provider['id'], 'upstream_model': 'upstream-model', 'input_price': '1', 'output_price': '2', 'cached_input_price': '0.5', 'priority': priority, 'max_input_tokens': 128000, 'max_output_tokens': 4096, 'enabled': True}, token)
    created = success('/api/v1/apikey/create', {'workspace_id': wid, 'name': 'Supply fixture key', 'billing_type': 'credit_balance', 'limits': {}}, token)
    kid = str(created['key']['id'])
    raw_kid = int(kid.split('_', 1)[1], 36) if kid.startswith('key_') else int(kid)
    request_id = str(uuid.uuid4())
    reserve_payload = {'workspace_id': raw_wid, 'apikey_id': raw_kid, 'request_id': request_id, 'model': slug, 'protocol': 'openai_chat_completions', 'max_output_tokens': 100, 'input_bound': 1000}
    reserve = success('/inner/api/v1/workspace-supply/reserve', reserve_payload, GATEWAY_TOKEN, True)
    assert str(reserve['provider_id']) == providers[1]['id'], 'Insufficient first provider must be skipped'
    replay = success('/inner/api/v1/workspace-supply/reserve', reserve_payload, GATEWAY_TOKEN, True)
    assert replay['replayed'] and replay['reservation_id'] == reserve['reservation_id']
    report = {'schema_version': 3, 'apikey_id': raw_kid, 'request_id': request_id, 'supply_reservation_id': reserve['reservation_id'], 'upstream_request_id': 'fixture-upstream-' + request_id, 'ts': datetime.now(timezone.utc).isoformat(), 'model': slug, 'response_model': 'upstream-model', 'request_path': '/v1/chat/completions', 'is_stream': False, 'latency_ms': 1, 'status': 'success', 'delivery_status': 'completed', 'token_detail': {'family': 'openai', 'usage': {'prompt_tokens': 1000, 'completion_tokens': 100, 'prompt_tokens_details': {'cached_tokens': 200}}}}
    success('/inner/api/v1/gateway/usage/report', report, GATEWAY_TOKEN, True)
    success('/inner/api/v1/gateway/usage/report', report, GATEWAY_TOKEN, True)
    for _ in range(100):
        current = success('/api/v1/workspace/providers?workspace_id=' + wid, token=token)['items']
        second = next(p for p in current if p['id'] == providers[1]['id'])
        if Decimal(second['available_balance']) == Decimal('0.9989'):
            break
        time.sleep(0.1)
    else:
        raise AssertionError('Durable supply usage settlement did not reach the exact expected balance')
    assert sql("SELECT count(*) FROM workspace_supply_ledger WHERE workspace_id=" + str(raw_wid) + " AND kind='settle'") == '1'
    ledger = success('/api/v1/workspace/providers/ledger?workspace_id=' + wid + '&provider_id=' + providers[1]['id'], token=token)['items']
    settled = [entry for entry in ledger if entry['kind'] == 'settle']
    assert len(settled) == 1 and Decimal(str(settled[0]['settled_cost'])) == Decimal('0.0011')
    print('PASS: authentication, Workspace isolation, provider/model CRUD, precise IDs, credit idempotency, priority fallback, reservation replay and durable exactly-once purchase settlement')


if __name__ == '__main__':
    main()
