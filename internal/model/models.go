package model

import (
	"time"
)

type ApiKeys struct {
	Id           int64     `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	KeyHash      string    `gorm:"column:key_hash;uniqueIndex;not null" json:"-"`
	BalanceMicro int64     `gorm:"column:balance_micro;not null;default:0" json:"balance_micro"`
	RpmLimit     int       `gorm:"column:rpm_limit;not null;default:60" json:"rpm_limit"`
	TpmLimit     int       `gorm:"column:tpm_limit;not null;default:60000" json:"tpm_limit"`
	Status       int8      `gorm:"column:status;not null;default:1" json:"status"`
	CreatedAt    time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (ApiKeys) TableName() string {
	return "api_keys"
}

type UsageLedger struct {
	Id               int64     `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	RequestId        string    `gorm:"column:request_id;not null;uniqueIndex" json:"request_id"`
	ApiKeyId         int64     `gorm:"column:api_key_id;not null;index:idx_key_time,priority:1" json:"api_key_id"`
	Model            string    `gorm:"column:model;not null" json:"model"`
	PromptTokens     int       `gorm:"column:prompt_tokens;not null" json:"prompt_tokens"`
	CompletionTokens int       `gorm:"column:completion_tokens;not null" json:"completion_tokens"`
	CostMicro        int64     `gorm:"column:cost_micro;not null" json:"cost_micro"`
	CreatedAt        time.Time `gorm:"column:created_at;index:idx_key_time,priority:2" json:"created_at"`
}

func (UsageLedger) TableName() string {
	return "usage_ledger"
}
