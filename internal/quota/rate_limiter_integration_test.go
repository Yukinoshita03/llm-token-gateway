package quota

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// 使用测试 Redis，每轮只写入独立的分钟计数器，交由脚本设置的 TTL 清理。
func TestAllowConcurrent(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR to run Redis integration tests")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, ContextTimeoutEnabled: true})
	defer client.Close()
	limiter := NewRateLimiter(client)

	const requests, tokens = 100, 100
	for _, tc := range []struct {
		name           string
		rpm, tpm, want int
	}{
		{"RPM", 10, 20000, 10},
		{"TPM", 100, 550, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			type result struct {
				ok  bool
				err error
			}
			// 跨自然分钟时两个窗口各自计数，换一个 key 重试一次。
			for range 2 {
				start := make(chan struct{})
				results := make(chan result, requests)
				now := time.Now()
				keyID := now.UnixNano()
				for range requests {
					go func() {
						<-start
						ok, err := limiter.Allow(ctx, keyID, tc.rpm, tc.tpm, tokens)
						results <- result{ok, err}
					}()
				}
				close(start)
				allowed := 0
				var firstErr error
				for range requests {
					r := <-results
					if r.err != nil && firstErr == nil {
						firstErr = r.err
					}
					if r.ok {
						allowed++
					}
				}
				if firstErr != nil {
					t.Fatal(firstErr)
				}
				if now.Unix()/60 != time.Now().Unix()/60 {
					continue
				}
				rpmKey, tpmKey := buildRateLimitKeys(keyID, now)
				counts, err := client.MGet(ctx, rpmKey, tpmKey).Result()
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("allowed=%d rejected=%d counters=%v", allowed, requests-allowed, counts)
				if allowed != tc.want || counts[0] != strconv.Itoa(tc.want) || counts[1] != strconv.Itoa(tc.want*tokens) {
					t.Fatalf("want %d allowed, RPM=%d TPM=%d", tc.want, tc.want, tc.want*tokens)
				}
				return
			}
			t.Fatal("could not finish within one minute window")
		})
	}
}
