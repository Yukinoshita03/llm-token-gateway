package quota

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/redis/go-redis/v9"
)

//go:embed pre_freeze.lua
var preFreezeLua string

var preFreezeScript = redis.NewScript(preFreezeLua)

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
