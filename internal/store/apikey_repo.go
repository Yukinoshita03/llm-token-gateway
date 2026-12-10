package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func HashRawKey(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return hex.EncodeToString(sum[:])
}

type ApiKeyRepository struct {
	db *gorm.DB
}

func NewApiKeyRepository(db *gorm.DB) *ApiKeyRepository {
	return &ApiKeyRepository{
		db: db,
	}
}

// 创建API Key（Insert）
func (r *ApiKeyRepository) CreateKey(ctx context.Context, apiKey *model.ApiKeys) error {
	return r.db.WithContext(ctx).Create(apiKey).Error
}

// 通过Id获取api key的整个信息
func (r *ApiKeyRepository) GetKeyByID(ctx context.Context, id int64) (*model.ApiKeys, error) {
	var apiKey model.ApiKeys
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&apiKey).Error
	if err != nil {
		return nil, err
	}
	return &apiKey, nil
}

// 通过 Hash 获取 api key 的整个信息（非主键单条查询用 Take 避免多余 ORDER BY id）
func (r *ApiKeyRepository) GetKeyByHash(ctx context.Context, hash string) (*model.ApiKeys, error) {
	var apiKey model.ApiKeys
	err := r.db.WithContext(ctx).Where("key_hash = ?", hash).Take(&apiKey).Error
	if err != nil {
		return nil, err
	}
	return &apiKey, nil
}
func (r *ApiKeyRepository) TopUp(ctx context.Context, id int64, deltaMicro int64) error {
	if deltaMicro <= 0 {
		return errors.New("deltaMicro must be positive")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key model.ApiKeys
		err := tx.Clauses(
			clause.Locking{
				Strength: clause.LockingStrengthUpdate,
			},
		).Where("id = ?", id).First(&key).Error
		if err != nil {
			return err
		}
		key.BalanceMicro += deltaMicro
		return tx.Model(&model.ApiKeys{}).Where("id = ?", id).Update("balance_micro", key.BalanceMicro).Error
	})
}
func (r *ApiKeyRepository) UpdateStatus(ctx context.Context, id int64, status int8) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key model.ApiKeys
		err := tx.Clauses(
			clause.Locking{
				Strength: clause.LockingStrengthUpdate,
			},
		).Where("id = ?", id).First(&key).Error
		if err != nil {
			return err
		}
		if key.Status == status {
			return nil
		}
		return tx.Model(&model.ApiKeys{}).Where("id = ?", id).Update("status", status).Error
	})
}
func (r *ApiKeyRepository) BatchInsertLedger(ctx context.Context, entries []model.UsageLedger) error {
	if len(entries) == 0 {
		return nil // 必须判空！否则 GORM CreateInBatches 传空切片会报错
	}
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{DoNothing: true}).
		CreateInBatches(entries, 100).Error
}

func (r *ApiKeyRepository) ListLedgerByKey(ctx context.Context, keyID int64, afterID int64, limit int) ([]model.UsageLedger, int64, bool, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	res := make([]model.UsageLedger, 0)
	q := r.db.WithContext(ctx).
		Where("api_key_id = ?", keyID).
		Order("id ASC").
		Limit(limit + 1) // 多查 1 条判断 hasMore，省掉昂贵的 COUNT(*)
	if afterID > 0 {
		q = q.Where("id > ?", afterID) // 游标翻页核心条件
	}

	if err := q.Find(&res).Error; err != nil { // Find 永远放最后！
		return nil, 0, false, err
	}

	hasMore := false
	if len(res) > limit {
		hasMore = true
		res = res[:limit] // 切掉多查出的那 1 条
	}

	var nextAfterID int64
	if len(res) > 0 {
		nextAfterID = res[len(res)-1].Id
	}
	return res, nextAfterID, hasMore, nil
}
