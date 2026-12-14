package quota

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed rate_limiter.lua
var rateLimitLua string

var rateLimitScript = redis.NewScript(rateLimitLua)

type RateLimiter struct {
	rdb *redis.Client
}

func NewRateLimiter(client *redis.Client) *RateLimiter {
	return &RateLimiter{
		rdb: client,
	}
}

func buildRateLimitKeys(keyID int64, now time.Time) (rpmKey, tpmKey string) {
	window := now.Unix() / 60
	rpmKey = fmt.Sprintf("rate:{%d}:rpm:%d", keyID, window)
	tpmKey = fmt.Sprintf("rate:{%d}:tpm:%d", keyID, window)
	return rpmKey, tpmKey
}

func (l *RateLimiter) Allow(
	ctx context.Context,
	keyID int64,
	rpmLimit int,
	tpmLimit int,
	estimatedTokens int,
) (bool, error) {
	rpmKey, tpmKey := buildRateLimitKeys(keyID, time.Now())
	doublekey := []string{rpmKey, tpmKey}
	cmd := rateLimitScript.Run(ctx, l.rdb, doublekey, rpmLimit, tpmLimit, estimatedTokens)
	if cmd.Err() != nil {
		return false, cmd.Err()
	}
	result, err := cmd.Int64()
	if err != nil {
		return false, fmt.Errorf("execute rate limit script: %w", err)
	}
	switch result {
	case 1:
		return true, nil
	case -1, -2:
		return false, nil
	default:
		return false, fmt.Errorf("unexpected rate limit result: %d", result)
	}
}
