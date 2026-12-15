# llm-token-gateway

Multi-tenant LLM Streaming Proxy & Real-Time Token Metering Gateway built in Go (`Gin` + `GORM` + `MySQL 8.0` + `Redis 7`).

## Core Scope (2 Core Tables, Zero CRUD Bloat)

- **Data Plane (Day 2–4)**:
  - Zero-buffer SSE streaming proxy over `net/http` (`http.Transport` pooling + `http.Flusher`) with local Mock SSE upstream
  - Dual-dimension Redis Lua rate limiting (**RPM + TPM**)
  - Atomic quota **pre-freeze -> stream end / client disconnect (`r.Context().Done()`) exact settlement**
  - Bounded `channel` + async batch worker (`CreateInBatches` + `ON CONFLICT DO NOTHING`) for immutable `usage_ledger`
  - Upstream `429/5xx` circuit breaker & automatic failover + `SIGTERM` graceful shutdown
- **Control Plane (Day 1)**:
  - Gin onion middleware chain (`RequestID`, `AccessLog`, `Recovery`)
  - Minimal API key management (`/v1/admin/keys`, top-up, status toggle, ledger query) backed by GORM + MySQL connection pool tuning

## Database Schema (2 Tables)

See `migrations/001_init.sql`:
1. `api_keys` — tenant key hash, balance in micro-units (`BIGINT`), `rpm_limit`, `tpm_limit`, `status`
2. `usage_ledger` — immutable billing ledger with `UNIQUE(request_id)` idempotency key

## Quick Start

```bash
# Option A: Docker Compose (MySQL 8.0 + Redis 7)
docker compose up -d

# Run unit tests with race detector
go test -race ./...

# Start gateway (uses MYSQL_DSN / GATEWAY_ADDR / UPSTREAM_URL or UPSTREAM_URLS / PPROF_ADDR env vars)
go run ./cmd/gateway
```

## Build Roadmap

- [x] **Day 1**: 2-table schema, Docker Compose, Gin middleware chain + control plane, GORM pool & zero-value safe repo, graceful shutdown
- [x] **Day 2**: Local Mock SSE upstream + zero-buffer `net/http` streaming proxy + client disconnect token tracking
- [x] **Day 3**: Redis Lua dual-dimension RPM/TPM limiter + quota pre-freeze & exact settle/refund
- [x] **Day 4**: Bounded `channel` async ledger batch writer + upstream circuit breaker failover
- [x] **Day 5**: Concurrency stress tests, benchmark (QPS / TTFT overhead), and `pprof` profiling

## Benchmarks (Mock SSE Loopback, Apple M1 Pro)

Measured with `go test -run=^$ -bench='BenchmarkGateway_' -benchmem -benchtime=2s ./internal/handler/...` (in-memory quota/ledger stubs):

- **End-to-End SSE Throughput**: `10130 req/s` (`98712 ns/op`, `88358 B/op`, `318 allocs/op`)
- **TTFT Overhead**: `78534 ns` (~0.079 ms) (`71364 ns` direct vs `149898 ns` via gateway)
- **Concurrency Stress (`TestChatHandler_ConcurrencyStress`)**: 200 concurrent requests with ~30% mid-stream client disconnects, zero negative balance, 100% ledger reconciliation
