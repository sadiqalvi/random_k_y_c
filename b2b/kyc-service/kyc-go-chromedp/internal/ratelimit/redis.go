package ratelimit

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis is the distributed Limiter (SOP-12 §8.3): all KYC workers — including
// customer-hosted ones pointed at the same Redis — share one honest budget, so
// they cannot collectively exceed CDC's per-account / per-IP / global thresholds.
//
// The whole multi-bucket check-and-consume runs in ONE Lua script, so it is atomic
// across workers: either every bucket pays a token or none does.
type Redis struct {
	rdb    *redis.Client
	prefix string
}

// NewRedis wraps a go-redis client. Keys are namespaced under prefix (default
// "kyc:rl:").
func NewRedis(rdb *redis.Client, prefix string) *Redis {
	if prefix == "" {
		prefix = "kyc:rl:"
	}
	return &Redis{rdb: rdb, prefix: prefix}
}

// NewRedisFromURL dials a Redis URL (redis://... / rediss://...).
func NewRedisFromURL(url, prefix string) (*Redis, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	return NewRedis(redis.NewClient(opt), prefix), nil
}

// tokenBucketScript refills and conditionally consumes across N buckets atomically.
// KEYS: one hash key per bucket. ARGV: now_ms, then (rate_per_min, burst) per bucket.
// Returns {1} on success, or {0, blocked_index(1-based), retry_after_ms} on block.
var tokenBucketScript = redis.NewScript(`
local now_ms = tonumber(ARGV[1])
local n = #KEYS
-- Phase 1: refill every bucket and verify each can pay one token.
local refilled = {}
for i = 1, n do
  local rate = tonumber(ARGV[2 + (i-1)*2])
  local burst = tonumber(ARGV[3 + (i-1)*2])
  if burst <= 0 then burst = rate end
  local data = redis.call('HMGET', KEYS[i], 'tokens', 'ts')
  local tokens = tonumber(data[1])
  local ts = tonumber(data[2])
  if tokens == nil then tokens = burst; ts = now_ms end
  local elapsed = (now_ms - ts) / 1000.0
  if elapsed < 0 then elapsed = 0 end
  tokens = tokens + elapsed * (rate / 60.0)
  if tokens > burst then tokens = burst end
  refilled[i] = tokens
  if tokens < 1 then
    -- persist the refill (time advanced), consume nothing, report the blocker.
    redis.call('HSET', KEYS[i], 'tokens', tokens, 'ts', now_ms)
    redis.call('PEXPIRE', KEYS[i], 120000)
    local retry_ms = math.ceil(60000.0 / rate)
    return {0, i, retry_ms}
  end
end
-- Phase 2: everyone can pay — consume one token from each.
for i = 1, n do
  local burst = tonumber(ARGV[3 + (i-1)*2])
  redis.call('HSET', KEYS[i], 'tokens', refilled[i] - 1, 'ts', now_ms)
  redis.call('PEXPIRE', KEYS[i], 120000)
end
return {1}
`)

func (r *Redis) Acquire(ctx context.Context, buckets ...Bucket) (Decision, error) {
	if len(buckets) == 0 {
		return Decision{Allowed: true}, nil
	}
	keys := make([]string, len(buckets))
	argv := make([]any, 0, 1+2*len(buckets))
	argv = append(argv, strconv.FormatInt(time.Now().UnixMilli(), 10))
	for i, b := range buckets {
		keys[i] = r.prefix + b.Key
		argv = append(argv, b.RatePerMin, b.Burst)
	}
	res, err := tokenBucketScript.Run(ctx, r.rdb, keys, argv...).Int64Slice()
	if err != nil {
		return Decision{}, err
	}
	if len(res) >= 1 && res[0] == 1 {
		return Decision{Allowed: true}, nil
	}
	d := Decision{Allowed: false}
	if len(res) >= 3 {
		idx := int(res[1]) - 1
		if idx >= 0 && idx < len(buckets) {
			d.Scope = buckets[idx].Key
		}
		d.RetryAfter = time.Duration(res[2]) * time.Millisecond
	}
	return d, nil
}

func (r *Redis) Close() error { return r.rdb.Close() }
