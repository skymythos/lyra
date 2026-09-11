#!/usr/bin/env python3
"""Verify supply APIs and durable settlement against an isolated local fixture.

The fixture bootstraps a disposable installation and supplies provider usage facts.
It never sends credentials or inference requests to a real upstream provider.
"""
import json
import os
import secrets
import subprocess
import urllib.error
import urllib.parse
import urllib.request
import uuid
from datetime import datetime, timezone
from decimal import Decimal

BASE = os.environ['SUPPLY_SMOKE_BASE_URL'].rstrip('/')
INNER = os.environ['SUPPLY_SMOKE_INNER_URL'].rstrip('/')
PG = os.environ['SUPPLY_SMOKE_PG_CONTAINER']
PG_USER = os.environ.get('SUPPLY_SMOKE_PG_USER', 'controlplane')
PG_DATABASE = os.environ.get('SUPPLY_SMOKE_PG_DATABASE', 'controlplane')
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


def login(email, password):
    return success('/api/v1/auth/login', {'email': email, 'password': password})['access_token']


def sql(statement):
    return subprocess.check_output(['docker', 'exec', PG, 'psql', '-U', PG_USER, '-d', PG_DATABASE, '-At', '-c', statement], text=True).strip()


def main():
    assert success('/api/v1/auth/bootstrap/status')['required'], 'Use an empty disposable database'
    email = 'admin-' + secrets.token_hex(8) + '@example.invalid'
    password = secrets.token_urlsafe(24) + 'aA1!'
    success('/api/v1/auth/bootstrap', {'email': email, 'password': password, 'name': 'Fixture admin', 'locale': 'en-US', 'timezone': 'UTC'})
    token = login(email, password)
    assert success('/api/v1/auth/bootstrap/status')['required'] is False
    context = success('/api/v1/platform/context', token=token)
    assert set(context) == {'user_id', 'role', 'is_admin'}
    member_email = 'member-' + secrets.token_hex(8) + '@example.invalid'
    member_password = secrets.token_urlsafe(24) + 'aA1!'
    member = success('/api/v1/member/create', {'name': 'Fixture member', 'email': member_email, 'password': member_password}, token)['member']
    member_token = login(member_email, member_password)
    status, denied = call('/api/v1/supply/providers', token=member_token)
    assert status in (200, 403) and denied.get('code') == 40301, 'Members must not manage procurement'
    providers = []
    for name in ('First', 'Second'):
        success('/api/v1/supply/providers/upsert', {'name': name, 'slug': name.lower(), 'base_urls': {'openai': 'https://1.1.1.1'}, 'api_key': 'fixture-' + secrets.token_hex(16), 'enabled': True}, token)
    providers = success('/api/v1/supply/providers', token=token)['items']
    assert len(providers) == 2
    providers.sort(key=lambda p: p['name'])
    for provider in providers:
        assert provider['api_key_configured'] and not provider.get('api_key')
        assert isinstance(provider['id'], str), 'Public IDs must preserve integer precision'
        amount = '0.001' if provider['name'] == 'First' else '1'
        credit = {'provider_id': provider['id'], 'amount': amount, 'idempotency_key': str(uuid.uuid4())}
        success('/api/v1/supply/providers/credit', credit, token)
        success('/api/v1/supply/providers/credit', credit, token)
    slug = 'supply-' + secrets.token_hex(4)
    success('/api/v1/supply/models/upsert', {'slug': slug, 'display_name': 'Supply fixture model', 'employee_input_price': '3', 'employee_output_price': '5', 'employee_cached_input_price': '1'}, token)
    model = success('/api/v1/supply/models', token=token)['items'][0]
    for provider in providers:
        success('/api/v1/supply/model-offers/upsert', {'model_id': model['id'], 'provider_id': provider['id'], 'upstream_model': 'upstream-model', 'input_price': '1', 'output_price': '2', 'cached_input_price': '0.5', 'weight': 1, 'protocols': ['openai_chat_completions'], 'max_input_tokens': 128000, 'max_output_tokens': 4096, 'enabled': True}, token)
    key = success('/api/v1/apikey/personal', token=token)['key']
    kid = str(key['id'])
    raw_kid = int(kid.split('_', 1)[1], 36)
    request_id = str(uuid.uuid4())
    reserve_payload = {'apikey_id': raw_kid, 'request_id': request_id, 'model': slug, 'protocol': 'openai_chat_completions', 'max_output_tokens': 100, 'input_bound': 1000}
    reserve = success('/inner/api/v1/supply/reserve', reserve_payload, GATEWAY_TOKEN, True)
    assert str(reserve['provider_id']) == providers[1]['id'], 'Insufficient first provider must be skipped'
    replay = success('/inner/api/v1/supply/reserve', reserve_payload, GATEWAY_TOKEN, True)
    assert replay['replayed'] and replay['reservation_id'] == reserve['reservation_id']
    success('/inner/api/v1/supply/claim', {'apikey_id': raw_kid, 'request_id': request_id, 'reservation_id': reserve['reservation_id'], 'affinity_version': reserve['affinity_version']}, GATEWAY_TOKEN, True)
    report = {'schema_version': 3, 'apikey_id': raw_kid, 'request_id': request_id, 'supply_reservation_id': reserve['reservation_id'], 'upstream_request_id': 'fixture-upstream-' + request_id, 'ts': datetime.now(timezone.utc).isoformat(), 'model': slug, 'response_model': 'upstream-model', 'request_path': '/v1/chat/completions', 'is_stream': False, 'latency_ms': 1, 'status': 'success', 'delivery_status': 'completed', 'token_detail': {'family': 'openai', 'usage': {'prompt_tokens': 1000, 'completion_tokens': 100, 'prompt_tokens_details': {'cached_tokens': 200}}}}
    first_report = success('/inner/api/v1/gateway/usage/report', report, GATEWAY_TOKEN, True)
    assert first_report['settled'] is True, 'Usage acknowledgement must follow transaction commit'
    replay_report = success('/inner/api/v1/gateway/usage/report', report, GATEWAY_TOKEN, True)
    assert replay_report['settled'] is True
    current = success('/api/v1/supply/providers', token=token)['items']
    second = next(p for p in current if p['id'] == providers[1]['id'])
    assert Decimal(second['available_balance']) == Decimal('0.9989'), 'Procurement must settle before acknowledgement'
    today = datetime.now(timezone.utc).date().isoformat()
    for period in ('day', 'month'):
        path = '/api/v1/billing/records?' + urllib.parse.urlencode({'period': period, 'from': today, 'to': today})
        bills = success(path, token=token)['items']
        assert len(bills) == 1 and bills[0]['requests'] == 1
        assert isinstance(bills[0]['amount_usd'], str) and Decimal(bills[0]['amount_usd']) == Decimal('0.0031')
        assert bills[0]['currency'] == 'USD'
        assert success(path, token=member_token)['items'] == [], 'Member statements must exclude other users'
    assert sql("SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tablename IN ('wallets','event_outbox','notifications','oauth_accounts','user_mfa_factors')") == '0'
    assert sql("SELECT count(*) FROM supply_ledger WHERE kind='settle'") == '1'
    ledger = success('/api/v1/supply/providers/ledger?provider_id=' + providers[1]['id'], token=token)['items']
    settled = [entry for entry in ledger if entry['kind'] == 'settle']
    assert len(settled) == 1 and Decimal(str(settled[0]['settled_cost'])) == Decimal('0.0011')
    assert sql("SELECT count(*) FROM usage_records WHERE request_id='" + request_id + "'") == '1'
    assert Decimal(sql("SELECT cost_usd FROM usage_records WHERE request_id='" + request_id + "'")) == Decimal('0.0031')
    logs = success('/api/v1/logs/list', token=token)['items']
    assert len(logs) == 1 and Decimal(str(logs[0]['cost_usd_exact'])) == Decimal('0.0031')
    assert 'discounted_cost_usd' not in logs[0]
    member_logs = success('/api/v1/logs/list', token=member_token)['items']
    assert member_logs == [], 'Members must not see another member\'s request'
    assert sql("SELECT count(*) FROM spend_budget_reservations WHERE status='reserved'") == '0'
    member_key = success('/api/v1/apikey/personal', token=member_token)['key']
    _, denied = call('/api/v1/apikey/reveal', {'key_id': member_key['id']}, token)
    assert denied.get('code') != 0, 'Administrator must not reveal another user secret'
    success('/api/v1/member/update', {'user_id': member['user_id'], 'access_status': 'suspended'}, token)
    status, denied = call('/api/v1/platform/context', token=member_token)
    assert status in (401, 403) and denied.get('code') != 0, 'Suspended user retained access'
    member_key_id = int(member_key['id'].split('_', 1)[1], 36)
    assert sql('SELECT status FROM api_keys WHERE id=' + str(member_key_id)) == 'disabled'
    _, denied = call('/api/v1/member/update', {'user_id': context['user_id'], 'access_status': 'suspended'}, token)
    assert denied.get('code') != 0, 'Administrator was able to suspend self'
    print('PASS: one-time bootstrap, member isolation, fixed Key, daily/monthly statements without wallets or workers, provider/model CRUD, procurement credit idempotency, reservation replay, claim, unified usage and exactly-once procurement/budget settlement')


if __name__ == '__main__':
    main()
