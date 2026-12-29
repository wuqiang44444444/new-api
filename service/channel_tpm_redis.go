package service

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
)

// Keep the partial second at the window's left boundary. Subtract from
// remaining capacity rather than adding potentially large token counts.
const admitChannelTPM = `
local now = tonumber(redis.call('TIME')[1])
local remaining = tonumber(ARGV[1])
local wanted = tonumber(ARGV[2])
local buckets = redis.call('HGETALL', KEYS[1])
for i = 1, #buckets, 2 do
    local second = tonumber(buckets[i])
    local used = tonumber(buckets[i+1])
    if not second or not used or second > now or second ~= math.floor(second) or used < 0 or used ~= math.floor(used) then
        return redis.error_reply('invalid capacity bucket')
    end
    if second < now - 60 then
        redis.call('HDEL', KEYS[1], buckets[i])
    elseif used > remaining then
        remaining = -1
    else
        remaining = remaining - used
    end
end
if wanted > remaining then
    -- Keep the longest suffix of recent buckets that fits alongside wanted.
    -- This also works after a limit reduction, without summing large counts.
    local usage = {}
    for i = 1, #buckets, 2 do
        usage[tonumber(buckets[i])] = tonumber(buckets[i+1])
    end
    local budget = tonumber(ARGV[1]) - wanted
    for second = now, now - 60, -1 do
        local used = usage[second] or 0
        if used > budget then return -(second + 61 - now) end
        budget = budget - used
    end
    return redis.error_reply('invalid capacity window')
end
redis.call('HINCRBY', KEYS[1], tostring(now), ARGV[2])
redis.call('EXPIRE', KEYS[1], 61)
return now
`

const releaseChannelTPM = `
local used = redis.call('HGET', KEYS[1], ARGV[1])
if used and tonumber(used) >= tonumber(ARGV[2]) then
    return redis.call('HINCRBY', KEYS[1], ARGV[1], '-' .. ARGV[2])
end
return 0
`

type channelTPMAdmission struct {
	possibleSends atomic.Int64
	client        *redis.Client
	key           string
	second        int64
	tokens        int64
}

// A positive delay is the earliest fit assuming no further traffic. Oversized
// inputs cannot fit even in an empty window and contribute no candidate delay.
func admitInputTokens(ctx context.Context, ch *model.Channel, tokens int64) (*channelTPMAdmission, int64, error) {
	if !ch.LimitsInputTPM() || !ch.ValidTPMLimit() || tokens <= 0 || tokens > model.MaxChannelTPM {
		return nil, 0, errors.New("invalid input capacity")
	}
	if tokens > *ch.TPMLimit {
		return nil, 0, nil
	}
	if !common.RedisEnabled || common.RDB == nil {
		return nil, 0, errors.New("input capacity store unavailable")
	}
	// go-redis v8 WithTimeout clones the options but shares the pool. Never
	// retry an increment/decrement after an ambiguous transport failure.
	client := common.RDB.WithTimeout(common.RDB.Options().ReadTimeout)
	client.Options().MaxRetries = 0
	key := "new-api:channel:tpm:{" + strconv.Itoa(ch.Id) + "}"
	second, err := client.Eval(ctx, admitChannelTPM, []string{key}, *ch.TPMLimit, tokens).Int64()
	if err != nil {
		return nil, 0, err
	}
	if second <= 0 {
		return nil, -second, nil
	}
	return &channelTPMAdmission{client: client, key: key, second: second, tokens: tokens}, 0, nil
}

func (a *channelTPMAdmission) release(ctx context.Context) {
	if a == nil || a.tokens == 0 || a.possibleSends.Load() != 0 {
		return
	}
	// An ambiguous release expires with the bucket. Never replay it.
	_ = a.client.Eval(context.WithoutCancel(ctx), releaseChannelTPM, []string{a.key}, a.second, a.tokens).Err()
}
