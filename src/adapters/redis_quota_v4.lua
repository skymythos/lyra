local state = KEYS[1]
local grants = KEYS[2]
local expiry = KEYS[3]

local grant_id = ARGV[1]
local owner = ARGV[2]
local generation = tonumber(ARGV[3])
local rpm_limit = tonumber(ARGV[4])
local tpm_limit = tonumber(ARGV[5])
local concurrency_limit = tonumber(ARGV[6])
local used_requests = tonumber(ARGV[7])
local estimated_tokens = tonumber(ARGV[8])
local actual_tokens = tonumber(ARGV[9])
local inflight = tonumber(ARGV[12])
local demand_requests = tonumber(ARGV[13])
local demand_tokens = tonumber(ARGV[14])
local available_rpm = tonumber(ARGV[15])
local available_tpm = tonumber(ARGV[16])
local allocated_concurrency = tonumber(ARGV[17])
local available_overdraft_rpm = tonumber(ARGV[20])
local available_overdraft_tpm = tonumber(ARGV[21])
local overdraft_concurrency = tonumber(ARGV[22])
local overdraft_requests = tonumber(ARGV[23])
local overdraft_tokens_used = tonumber(ARGV[24])
local want_rpm = tonumber(ARGV[27])
local want_tpm = tonumber(ARGV[28])
local want_concurrency = tonumber(ARGV[29])
local lease_ms = tonumber(ARGV[30])
local observed_requests = tonumber(ARGV[31])
local batch_sequence = tonumber(ARGV[32])
local batch_fingerprint = ARGV[33]
local demand_input_tokens = tonumber(ARGV[34])
local want_input_tpm = tonumber(ARGV[35])
local source_generation = tonumber(ARGV[36])
local allow_grant = tonumber(ARGV[37])

local batch_owner = owner .. ':' .. source_generation
local batch_sequence_field = 'batch_sequence:' .. batch_owner
local batch_fingerprint_field = 'batch_fingerprint:' .. batch_owner
local batch_result_field = 'batch_result:' .. batch_owner
local previous_sequence = tonumber(redis.call('HGET', state, batch_sequence_field))
if previous_sequence then
  if previous_sequence == batch_sequence then
    if redis.call('HGET', state, batch_fingerprint_field) ~= batch_fingerprint then
      return redis.error_reply('quota sync sequence reused with a different payload')
    end
    local replay = redis.call('HGET', state, batch_result_field)
    if replay then return cjson.decode(replay) end
  elseif previous_sequence > batch_sequence then
    return redis.error_reply('quota sync sequence is stale')
  end
end

local now_parts = redis.call('TIME')
local now_ms = tonumber(now_parts[1]) * 1000 + math.floor(tonumber(now_parts[2]) / 1000)
local current_generation = tonumber(redis.call('HGET', state, 'generation'))
if current_generation and generation < current_generation then
  return {'0', '0', '0', '0', '0', '0', tostring(now_ms + lease_ms)}
end

local function remove_grant(id)
  redis.call('HDEL', grants,
    id .. ':r', id .. ':t', id .. ':c', id .. ':or', id .. ':ot', id .. ':oc', id .. ':e')
  redis.call('ZREM', expiry, id)
end

if current_generation and current_generation ~= generation then
  local old = redis.call('ZRANGE', expiry, 0, -1)
  for _, id in ipairs(old) do remove_grant(id) end
end
local expired = redis.call('ZRANGEBYSCORE', expiry, '-inf', now_ms)
for _, id in ipairs(expired) do remove_grant(id) end

local current_r = tonumber(redis.call('HGET', grants, grant_id .. ':r')) or available_rpm
local current_t = tonumber(redis.call('HGET', grants, grant_id .. ':t')) or available_tpm
local current_c = tonumber(redis.call('HGET', grants, grant_id .. ':c')) or allocated_concurrency
local current_or = tonumber(redis.call('HGET', grants, grant_id .. ':or')) or available_overdraft_rpm
local current_ot = tonumber(redis.call('HGET', grants, grant_id .. ':ot')) or available_overdraft_tpm
local current_oc = tonumber(redis.call('HGET', grants, grant_id .. ':oc')) or overdraft_concurrency

current_r = math.max(0, current_r - used_requests)
current_or = math.max(0, current_or - overdraft_requests)
current_t = math.max(0, current_t - estimated_tokens)
current_ot = math.max(0, current_ot - overdraft_tokens_used)

local second = math.floor(now_ms / 1000)
local slot = second % 60
local prefix = 'observation:' .. slot .. ':'
local prior_at = tonumber(redis.call('HGET', state, prefix .. 'at')) or 0
if prior_at ~= second then
  redis.call('HSET', state, prefix .. 'at', second,
    prefix .. 'requests', 0, prefix .. 'total_tokens', 0, prefix .. 'input_tokens', 0)
end
redis.call('HINCRBY', state, prefix .. 'requests', observed_requests)
redis.call('HINCRBY', state, prefix .. 'total_tokens', actual_tokens)
redis.call('HINCRBY', state, prefix .. 'input_tokens', overdraft_tokens_used)

local observed_r = 0
local observed_total = 0
local observed_input = 0
for index = 0, 59 do
  local observed_prefix = 'observation:' .. index .. ':'
  local at = tonumber(redis.call('HGET', state, observed_prefix .. 'at')) or 0
  if at >= second - 59 and at <= second then
    observed_r = observed_r + (tonumber(redis.call('HGET', state, observed_prefix .. 'requests')) or 0)
    observed_total = observed_total + (tonumber(redis.call('HGET', state, observed_prefix .. 'total_tokens')) or 0)
    observed_input = observed_input + (tonumber(redis.call('HGET', state, observed_prefix .. 'input_tokens')) or 0)
  end
end

local other_r = 0
local other_t = 0
local other_c = 0
local other_or = 0
local other_ot = 0
local other_oc = 0
local active = redis.call('ZRANGEBYSCORE', expiry, now_ms + 1, '+inf')
for _, id in ipairs(active) do
  if id ~= grant_id then
    other_r = other_r + (tonumber(redis.call('HGET', grants, id .. ':r')) or 0)
    other_t = other_t + (tonumber(redis.call('HGET', grants, id .. ':t')) or 0)
    other_c = other_c + (tonumber(redis.call('HGET', grants, id .. ':c')) or 0)
    other_or = other_or + (tonumber(redis.call('HGET', grants, id .. ':or')) or 0)
    other_ot = other_ot + (tonumber(redis.call('HGET', grants, id .. ':ot')) or 0)
    other_oc = other_oc + (tonumber(redis.call('HGET', grants, id .. ':oc')) or 0)
  end
end

local rpm_elastic = math.floor(rpm_limit * 0.05)
local tpm_input_cap = tpm_limit + math.floor(tpm_limit * 0.05)
local concurrency_elastic = math.floor(concurrency_limit * 0.05)
if allow_grant == 0 then
  want_rpm = 0
  want_tpm = 0
  want_input_tpm = 0
  want_concurrency = 0
end

local normal_r_available = math.max(0, rpm_limit - observed_r - other_r)
current_r = math.min(want_rpm, normal_r_available)
local rpm_remaining = math.max(0, want_rpm - current_r)
local elastic_r_available = math.max(0, rpm_limit + rpm_elastic - observed_r - other_r - other_or - current_r)
current_or = math.min(rpm_remaining, elastic_r_available)

local total_available = math.max(0, tpm_limit - observed_total - other_t)
local input_available = math.max(0, tpm_input_cap - observed_input - other_ot)
if want_tpm <= total_available and want_input_tpm <= input_available then
  current_t = want_tpm
  current_ot = want_input_tpm
elseif want_input_tpm <= input_available then
  current_t = 0
  current_ot = want_input_tpm
else
  current_t = 0
  current_ot = 0
end

local normal_c_available = math.max(0, concurrency_limit - other_c)
current_c = math.min(want_concurrency, normal_c_available)
local concurrency_remaining = math.max(0, want_concurrency - current_c)
local elastic_c_available = math.max(0,
  concurrency_limit + concurrency_elastic - other_c - other_oc - current_c)
current_oc = math.min(concurrency_remaining, elastic_c_available)

local expires_at = now_ms + lease_ms
redis.call('HSET', state,
  'generation', generation, 'rpm_limit', rpm_limit, 'tpm_limit', tpm_limit,
  'concurrency_limit', concurrency_limit,
  'observed_requests_total', observed_r, 'observed_tokens_total', observed_total,
  'observed_input_tokens_total', observed_input,
  'inflight:' .. owner, inflight,
  'demand_requests:' .. owner, demand_requests, 'demand_tokens:' .. owner, demand_tokens,
  'demand_input_tokens:' .. owner, demand_input_tokens)
redis.call('HSET', grants,
  grant_id .. ':r', current_r, grant_id .. ':t', current_t, grant_id .. ':c', current_c,
  grant_id .. ':or', current_or, grant_id .. ':ot', current_ot, grant_id .. ':oc', current_oc,
  grant_id .. ':e', expires_at)
redis.call('ZADD', expiry, expires_at, grant_id)

local reserved_r = other_r + current_r
local reserved_t = other_t + current_t
local reserved_c = other_c + current_c
local rpm_available = math.max(0, rpm_limit - observed_r)
local tpm_available = math.max(0, tpm_limit - observed_total)
local concurrency_used = other_c + other_oc + current_c + current_oc
local concurrency_available = math.max(0, concurrency_limit - concurrency_used)
local result = {
  tostring(current_r), tostring(current_t), tostring(current_c),
  tostring(current_or), tostring(current_ot), tostring(current_oc), tostring(expires_at),
  tostring(now_ms),
  tostring(rpm_limit), tostring(observed_r), tostring(observed_r), tostring(rpm_available), tostring(reserved_r),
  tostring(tpm_limit), tostring(observed_total), tostring(observed_total), tostring(tpm_available), tostring(reserved_t),
  tostring(concurrency_limit), tostring(concurrency_used), tostring(concurrency_available), tostring(reserved_c)
}
redis.call('HSET', state, batch_sequence_field, batch_sequence,
  batch_fingerprint_field, batch_fingerprint, batch_result_field, cjson.encode(result))
redis.call('EXPIRE', state, 86400)
redis.call('EXPIRE', grants, 86400)
redis.call('EXPIRE', expiry, 86400)
return result
