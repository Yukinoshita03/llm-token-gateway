package quota

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/redis/go-redis/v9"
)

//go:embed pre_freeze.lua
var preFreezeLua string

//go:embed settle.lua
var settleLua string

var (
	preFreezeScript = redis.NewScript(preFreezeLua)
	settleScript    = redis.NewScript(settleLua)
)

type QuotaService struct {
	rdb *redis.Client
}

func NewQuotaService(client *redis.Client) *QuotaService {
	return &QuotaService{rdb: client}
}

func balanceKey(keyID int64) string {
	return fmt.Sprintf("quota:{%d}:balance", keyID)
}

// PreFreeze 首次从 initialMicro 初始化可用余额，随后仅按 Redis 余额预扣。
// 余额不足返回 false, nil。尚无请求级幂等，执行结果不确定时不能直接重试。
func (s *QuotaService) PreFreeze(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error) {
	if keyID <= 0 || initialMicro < 0 || estimatedMicro <= 0 {
		return false, fmt.Errorf("invalid key ID, initial balance or freeze amount")
	}

	keys := []string{balanceKey(keyID)}
	result, err := preFreezeScript.Run(ctx, s.rdb, keys, initialMicro, estimatedMicro).Int64()
	if err != nil {
		return false, fmt.Errorf("pre-freeze quota: %w", err)
	}
	switch result {
	case 1:
		return true, nil
	case 0:
		return false, nil
	default:
		return false, fmt.Errorf("unexpected pre-freeze result: %d", result)
	}
}

// Settle 按实际费用对预冻结金额多退少补：
// actualMicro < frozenMicro 时退还差额；actualMicro > frozenMicro 时补扣差额（允许扣成负数）。
func (s *QuotaService) Settle(ctx context.Context, keyID, frozenMicro, actualMicro int64) error {
	if keyID <= 0 || frozenMicro <= 0 || actualMicro < 0 {
		return fmt.Errorf("invalid key ID, frozen amount or actual amount")
	}

	delta := frozenMicro - actualMicro
	if delta == 0 {
		return nil
	}

	keys := []string{balanceKey(keyID)}
	if err := settleScript.Run(ctx, s.rdb, keys, delta).Err(); err != nil {
		return fmt.Errorf("settle quota: %w", err)
	}
	return nil
}
