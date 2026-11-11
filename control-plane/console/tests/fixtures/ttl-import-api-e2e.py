#!/usr/bin/env python3
"""Exercise atomic import against disposable local Platform, PostgreSQL and Redis."""
from contextlib import ExitStack
from pathlib import Path
import json
import os
import secrets
import shutil
import subprocess
import sys
import tempfile
import uuid

ROOT = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(ROOT / 'scripts'))
import test_usage_settlement_e2e as h


def main():
    identity = uuid.uuid4().hex[:12]
    pg, redis = f'decision-ui-pg-{identity}', f'decision-ui-redis-{identity}'
    created = []
    process = None
    with ExitStack() as stack:
        tmp = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix='decision-ui-api-')))
        log = stack.enter_context(tempfile.TemporaryFile(mode='w+'))
        config = tmp / 'configs'
        config.mkdir()
        for name in ('config.yaml', 'manufacturers.yaml', 'supply_provider_templates.yaml'):
            shutil.copyfile(h.PLATFORM / 'configs' / name, config / name)
        try:
            binary = tmp / 'server'
            subprocess.run(['go', 'build', '-o', str(binary), './cmd/server'], cwd=h.PLATFORM, check=True)
            h.docker('run','--rm','-d','--name',pg,'-e',f'POSTGRES_USER={h.PG_USER}','-e',f'POSTGRES_DB={h.PG_DATABASE}','-e','POSTGRES_HOST_AUTH_METHOD=trust','-p','127.0.0.1::5432',h.PG_IMAGE)
            created.append(pg)
            h.docker('run','--rm','-d','--name',redis,'-p','127.0.0.1::6379',h.REDIS_IMAGE)
            created.append(redis)
            pg_port, redis_port = h.container_port(pg,5432), h.container_port(redis,6379)
            h.wait_until(lambda:h.docker('exec',pg,'pg_isready','-h','127.0.0.1','-U',h.PG_USER,'-d',h.PG_DATABASE) != '', 'PostgreSQL')
            h.wait_until(lambda:h.docker('exec',redis,'redis-cli','PING') == 'PONG','Redis')
            h.docker('exec','-i',pg,'psql','-U',h.PG_USER,'-d',h.PG_DATABASE,'-v','ON_ERROR_STOP=1',input_bytes=h.SCHEMA.read_bytes())
            public_port, inner_port = h.port(), h.port()
            public = f'http://127.0.0.1:{public_port}'
            env = h.clean_process_env()
            env.update({'HOME':str(tmp),'PLATFORM_ENV':'smoke','PLATFORM_BOOTSTRAP_SECRET_ID':'',
                'PLATFORM_AUTH_JWT_SECRET':secrets.token_hex(32),'PLATFORM_AUTH_INTERNAL_API_TOKEN':secrets.token_hex(32),
                'PLATFORM_CONFIG_ENCRYPT_KEY':secrets.token_hex(32),'PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN':secrets.token_hex(32),
                'PLATFORM_DATA_DATABASE_PRIMARY_DSN':f'postgres://{h.PG_USER}@127.0.0.1:{pg_port}/{h.PG_DATABASE}?sslmode=disable',
                'PLATFORM_DATA_DATABASE_ANALYTICS_DSN':'','PLATFORM_DATA_REDIS_ADDR':f'127.0.0.1:{redis_port}',
                'PLATFORM_DATA_REDIS_PASSWORD':'','PLATFORM_DATA_REDIS_DB':'0','PLATFORM_DATA_REDIS_TLS':'false',
                'PLATFORM_SERVER_PUBLIC_HTTP_ADDR':f'127.0.0.1:{public_port}','PLATFORM_SERVER_INTERNAL_HTTP_ADDR':f'127.0.0.1:{inner_port}',
                'PLATFORM_DATA_MODEL_CATALOG_BASE_URL':'','PLATFORM_DATA_MODEL_CATALOG_API_KEY':''})
            process = h.process(binary,tmp,env,log,config)
            h.wait_until(lambda:h.healthy(public),'Platform')
            admin={'email':f'admin-{identity}@example.invalid','password':secrets.token_urlsafe(24)+'aA1!','name':'Fixture admin'}
            h.api(public,'/api/v1/auth/bootstrap',admin)
            token=h.api(public,'/api/v1/auth/login',admin)['access_token']
            h.api(public,'/api/v1/supply/providers/upsert',{'name':'Fixture provider','slug':'fixture-provider','base_urls':{'openai':'https://example.test/v1','anthropic':'https://example.test/anthropic'},'api_key':'fixture-key','enabled':True},token)
            provider=h.api(public,'/api/v1/supply/providers',token=token)['items'][0]['id']
            def entry(slug):
                return {'model_slug':slug,'model_display_name':slug,'model_modalities':['text','image'],
                    'employee_input_price':'0','employee_output_price':'0','employee_cached_input_price':'0','employee_cache_write_price':'0.25',
                    'upstream_model':slug,'protocols':['openai_decisions'],'input_price':'1','output_price':'0','cached_input_price':'0','cache_write_price':'0',
                    'max_billable_input_tokens':200,'max_input_tokens':1000,'max_output_tokens':1,'weight':1,'enabled':True}
            h.api(public,'/api/v1/supply/providers/import',{'provider_id':provider,'models':[entry('atomic-success')]},token)
            rows=h.api(public,'/api/v1/supply/models',token=token)['items']
            model=next(x for x in rows if x['slug']=='atomic-success')
            h.check(model['modalities']==['text','image'] and model['employee_cache_write_price']=='0.25' and model['offers'][0]['cache_write_price']=='0' and model['offers'][0]['max_billable_input_tokens']==200,'successful import fields differ')
            flat=entry('flat-success')
            flat.update({'protocols':['openai_chat_completions'], 'output_price':'2', 'employee_output_price':'3', 'cache_write_price':None, 'employee_cache_write_price':None, 'cache_write_pricing_contract':'flat_total_v1', 'cache_write_flat_price':'0', 'employee_cache_write_flat_price':'0.125'})
            h.api(public,'/api/v1/supply/providers/import',{'provider_id':provider,'models':[flat]},token)
            flat_model=next(x for x in h.api(public,'/api/v1/supply/models',token=token)['items'] if x['slug']=='flat-success')
            h.check(flat_model['employee_cache_write_flat_price']=='0.125' and flat_model['employee_cache_write_price'] is None, 'flat retail value differs')
            flat_offer=flat_model['offers'][0]
            h.check(flat_offer['cache_write_flat_price']=='0' and flat_offer['cache_write_price'] is None and flat_offer['cache_write_pricing_contract']=='flat_total_v1','flat offer value differs')
            h.api(public,'/api/v1/supply/models/upsert',{'id':flat_model['id'],'slug':flat_model['slug'],'display_name':'Flat renamed','modalities':['text','image'],'employee_input_price':'0','employee_output_price':'3','employee_cached_input_price':'0'},token)
            flat_model=next(x for x in h.api(public,'/api/v1/supply/models',token=token)['items'] if x['slug']=='flat-success')
            h.check(flat_model['employee_cache_write_flat_price']=='0.125','omitted flat retail price overwritten')
            h.api(public,'/api/v1/supply/model-offers/upsert',{'id':flat_offer['id'],'model_id':flat_model['id'],'provider_id':provider,'upstream_model':'flat-success','protocols':['openai_chat_completions'],'input_price':'1','output_price':'2','cached_input_price':'0','max_input_tokens':1000,'max_output_tokens':1,'max_billable_input_tokens':200,'weight':2,'enabled':True},token)
            saved_offer=next(x for x in h.api(public,'/api/v1/supply/models',token=token)['items'] if x['slug']=='flat-success')['offers'][0]
            h.check(saved_offer['cache_write_flat_price']=='0' and saved_offer['cache_write_pricing_contract']=='flat_total_v1','omitted flat offer fields overwritten')
            print('PASS: flat text pricing independent from decision price, zero and omitted round-trip')
            ttl=entry('ttl-success')
            ttl.update({'protocols':['anthropic_messages','openai_responses'], 'output_price':'2', 'employee_output_price':'3', 'cache_write_price':None, 'employee_cache_write_price':None, 'cache_write_pricing_contract':'ttl_split_v1'})
            for tier in ('5m','1h','30m','12h'):
                ttl[f'cache_write_{tier}_price']='0'
                ttl[f'employee_cache_write_{tier}_price']='0.125'
            h.api(public,'/api/v1/supply/providers/import',{'provider_id':provider,'models':[ttl]},token)
            ttl_model=next(x for x in h.api(public,'/api/v1/supply/models',token=token)['items'] if x['slug']=='ttl-success')
            ttl_offer=ttl_model['offers'][0]
            for tier in ('5m','1h','30m','12h'):
                h.check(ttl_model[f'employee_cache_write_{tier}_price']=='0.125' and ttl_offer[f'cache_write_{tier}_price']=='0', f'{tier} price differs')
            h.api(public,'/api/v1/supply/models/upsert',{'id':ttl_model['id'],'slug':ttl_model['slug'],'display_name':'TTL renamed','modalities':['text','image'],'employee_input_price':'0','employee_output_price':'3','employee_cached_input_price':'0'},token)
            ttl_model=next(x for x in h.api(public,'/api/v1/supply/models',token=token)['items'] if x['slug']=='ttl-success')
            h.check(ttl_model['employee_cache_write_5m_price']=='0.125', 'omitted TTL retail overwritten')
            missing=dict(ttl, model_slug='ttl-missing', employee_cache_write_12h_price=None)
            status,body=h.http_json(public,'/api/v1/supply/providers/import',{'provider_id':provider,'models':[missing]},token)
            h.check(status==422 or (status==200 and body.get('code') != 0), 'missing TTL price accepted')
            h.check(h.sql(pg,"SELECT count(*) FROM supply_models WHERE slug='ttl-missing'")=='0','invalid TTL import left a model')
            print('PASS: mixed upstream TTL zero, omission and missing-price rollback')
            h.api(public,'/api/v1/supply/models/upsert',{'slug':'bad-existing','display_name':'Bad existing','modalities':['text'],'employee_input_price':'0','employee_output_price':'1','employee_cached_input_price':'0','employee_cache_write_price':'0'},token)
            existing=next(x for x in h.api(public,'/api/v1/supply/models',token=token)['items'] if x['slug']=='bad-existing')
            bad=entry('ignored'); bad.pop('model_slug'); bad.pop('model_display_name'); bad.pop('model_modalities'); bad['model_id']=existing['id']
            status,body=h.http_json(public,'/api/v1/supply/providers/import',{'provider_id':provider,'models':[entry('atomic-rollback'),bad]},token)
            h.check(status==422 or (status==200 and body.get('code') != 0), f'expected validation failure, got HTTP {status}')
            h.check(h.sql(pg,"SELECT count(*) FROM supply_models WHERE slug='atomic-rollback'")=='0','failed batch left a model')
            h.check(h.sql(pg,"SELECT count(*) FROM supply_model_offers WHERE upstream_model='atomic-rollback'")=='0','failed batch left an offer')
            print('PASS: real Platform API isolated PostgreSQL success + second-row rollback')
        finally:
            if process is not None: h.stop_process(process)
            for name in reversed(created): h.docker('rm','-f',name)

if __name__=='__main__': main()
