package quota

import (
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestPreFreezeInvalidInput(t *testing.T) {
	s := NewQuotaService(nil) // 无效参数应在访问 Redis 前被拒绝。
	for _, tc := range [][3]int64{{0, 100, 1}, {1, -1, 1}, {1, 100, -1}, {1, 100, 0}} {
		if ok, err := s.PreFreeze(t.Context(), tc[0], tc[1], tc[2]); ok || err == nil {
			t.Errorf("accepted invalid input %v", tc)
		}
	}
}

func TestSettleInvalidInputAndNoop(t *testing.T) {
	s := NewQuotaService(nil) // 无效参数或差额为 0 时不应访问 Redis。
	for _, tc := range [][3]int64{{0, 100, 50}, {1, 0, 50}, {1, -1, 50}, {1, 100, -1}} {
		if err := s.Settle(t.Context(), tc[0], tc[1], tc[2]); err == nil {
			t.Errorf("accepted invalid settle input %v", tc)
		}
	}
	if err := s.Settle(t.Context(), 1, 100, 100); err != nil {
		t.Errorf("exact match settle should no-op without Redis, got err=%v", err)
	}
}

func TestPreFreezeRedis(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR to run Redis integration tests")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, ContextTimeoutEnabled: true, MaxRetries: -1})
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := NewQuotaService(client)
	newID := func(t *testing.T) int64 {
		t.Helper()
		id := time.Now().UnixNano()
		key := balanceKey(id)
		if n, err := client.Exists(ctx, key).Result(); err != nil || n != 0 {
			t.Fatalf("test key unavailable: exists=%d err=%v", n, err)
		}
		t.Cleanup(func() {
			if err := client.Del(ctx, key).Err(); err != nil {
				t.Error(err)
			}
		})
		return id
	}
	checkBalance := func(t *testing.T, id, want int64) {
		t.Helper()
		got, err := client.Get(ctx, balanceKey(id)).Int64()
		if err != nil || got != want {
			t.Fatalf("balance=%d err=%v, want %d", got, err, want)
		}
	}
	t.Run("initialize_once", func(t *testing.T) {
		id := newID(t)
		for _, tc := range []struct {
			amount int64
			ok     bool
			left   int64
		}{{8000, true, 2000}, {8000, false, 2000}, {2000, true, 0}, {1, false, 0}} {
			ok, err := s.PreFreeze(ctx, id, 10000, tc.amount)
			if err != nil || ok != tc.ok {
				t.Fatalf("freeze %d: ok=%t err=%v", tc.amount, ok, err)
			}
			checkBalance(t, id, tc.left)
		}
	})
	t.Run("int64_precision", func(t *testing.T) {
		id := newID(t)
		if ok, err := s.PreFreeze(ctx, id, math.MaxInt64-1, math.MaxInt64); err != nil || ok {
			t.Fatalf("overspend: ok=%t err=%v", ok, err)
		}
		checkBalance(t, id, math.MaxInt64-1)
	})
	t.Run("invalid_balance", func(t *testing.T) {
		id := newID(t)
		if err := client.Set(ctx, balanceKey(id), "bad", 0).Err(); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.PreFreeze(ctx, id, 10000, 1); ok || err == nil {
			t.Fatal("expected invalid balance error")
		}
	})
	t.Run("concurrent_first_use", func(t *testing.T) {
		id := newID(t)
		const requests = 100
		start := make(chan struct{})
		type result struct {
			ok  bool
			err error
		}
		results := make(chan result, requests)
		for range requests {
			go func() {
				<-start
				ok, err := s.PreFreeze(ctx, id, 10000, 800)
				results <- result{ok, err}
			}()
		}
		close(start)
		allowed := 0
		for range requests {
			r := <-results
			if r.err != nil {
				t.Error(r.err)
			} else if r.ok {
				allowed++
			}
		}
		if allowed != 12 {
			t.Errorf("allowed=%d, want 12", allowed)
		}
		checkBalance(t, id, 400)
		t.Logf("requests=%d allowed=%d", requests, allowed)
	})
	t.Run("settle_refund_and_negative_overage", func(t *testing.T) {
		id := newID(t)
		// 1. 初始 10000，预冻 5000 -> 剩余 5000；实际只花 1200 -> 退 3800 -> 剩余 8800。
		if ok, err := s.PreFreeze(ctx, id, 10000, 5000); err != nil || !ok {
			t.Fatalf("pre-freeze 5000: ok=%t err=%v", ok, err)
		}
		if err := s.Settle(ctx, id, 5000, 1200); err != nil {
			t.Fatalf("settle refund: %v", err)
		}
		checkBalance(t, id, 8800)

		// 2. 上游失败 actual=0 -> 全额退还 8800。
		if ok, err := s.PreFreeze(ctx, id, 10000, 8800); err != nil || !ok {
			t.Fatalf("pre-freeze 8800: ok=%t err=%v", ok, err)
		}
		if err := s.Settle(ctx, id, 8800, 0); err != nil {
			t.Fatalf("settle full refund: %v", err)
		}
		checkBalance(t, id, 8800)

		// 3. 超支补扣允许扣成负数，并阻止后续 PreFreeze（返回 false, nil 而非报错）。
		if ok, err := s.PreFreeze(ctx, id, 10000, 8800); err != nil || !ok {
			t.Fatalf("pre-freeze 8800 again: ok=%t err=%v", ok, err)
		}
		if err := s.Settle(ctx, id, 8800, 8860); err != nil {
			t.Fatalf("settle overage: %v", err)
		}
		checkBalance(t, id, -60)

		if ok, err := s.PreFreeze(ctx, id, 10000, 1); err != nil || ok {
			t.Fatalf("negative balance should deny PreFreeze without error: ok=%t err=%v", ok, err)
		}
		checkBalance(t, id, -60)
	})
	t.Run("settle_uninitialized_and_invalid_balance", func(t *testing.T) {
		id := newID(t)
		if err := s.Settle(ctx, id, 100, 50); err == nil {
			t.Fatal("expected error for uninitialized balance")
		}
		if err := client.Set(ctx, balanceKey(id), "-0", 0).Err(); err != nil {
			t.Fatal(err)
		}
		if err := s.Settle(ctx, id, 100, 50); err == nil {
			t.Fatal("expected error for invalid balance -0")
		}
		if ok, err := s.PreFreeze(ctx, id, 10000, 1); ok || err == nil {
			t.Fatal("expected PreFreeze error for invalid balance -0")
		}
	})
}
