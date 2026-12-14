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
}
