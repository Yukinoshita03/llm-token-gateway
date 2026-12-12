package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestOpenRedis 使用指定的 Redis 实例，只执行 PING，不写数据。
func TestOpenRedis(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR to run the Redis integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := OpenRedis(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	if client == nil {
		t.Fatal("OpenRedis returned a nil client without an error")
	}
	defer client.Close()

	if client.Options().Addr != addr {
		t.Fatalf("client address = %q, want %q", client.Options().Addr, addr)
	}
	pong, err := client.Ping(ctx).Result()
	if err != nil || pong != "PONG" {
		t.Fatalf("PING = (%q, %v), want PONG", pong, err)
	}
}
