CREATE DATABASE IF NOT EXISTS llm_gateway
  DEFAULT CHARACTER SET utf8mb4
  DEFAULT COLLATE utf8mb4_unicode_ci;

USE llm_gateway;

-- 1. Tenant API key, quota limits, and balance (in micro-units: 1 USD = 1_000_000 micro)
CREATE TABLE IF NOT EXISTS api_keys (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  key_hash CHAR(64) NOT NULL UNIQUE,
  balance_micro BIGINT NOT NULL DEFAULT 0,
  rpm_limit INT NOT NULL DEFAULT 60,
  tpm_limit INT NOT NULL DEFAULT 60000,
  status TINYINT NOT NULL DEFAULT 1 COMMENT '1=active, 0=disabled',
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 2. Immutable billing ledger (idempotent on request_id)
CREATE TABLE IF NOT EXISTS usage_ledger (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  request_id VARCHAR(64) NOT NULL UNIQUE,
  api_key_id BIGINT NOT NULL,
  model VARCHAR(64) NOT NULL,
  prompt_tokens INT NOT NULL,
  completion_tokens INT NOT NULL,
  cost_micro BIGINT NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_key_time (api_key_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
