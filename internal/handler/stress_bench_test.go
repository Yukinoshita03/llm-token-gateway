package handler_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/breaker"
	"github.com/Yukinoshita03/llm-token-gateway/internal/handler"
	"github.com/Yukinoshita03/llm-token-gateway/internal/ledger"
	"github.com/Yukinoshita03/llm-token-gateway/internal/middleware"
	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/Yukinoshita03/llm-token-gateway/internal/quota"
	"github.com/gin-gonic/gin"
)

type atomicQuotaStore struct {
	mu           sync.Mutex
	balanceMicro int64
	minObserved  int64
}

func newAtomicQuotaStore(initial int64) *atomicQuotaStore {
	return &atomicQuotaStore{balanceMicro: initial, minObserved: initial}
}

func (s *atomicQuotaStore) PreFreeze(_ context.Context, _ int64, _ int64, estimatedMicro int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.balanceMicro < estimatedMicro {
		return false, nil
	}
	s.balanceMicro -= estimatedMicro
	if s.balanceMicro < s.minObserved {
		s.minObserved = s.balanceMicro
	}
	return true, nil
}

func (s *atomicQuotaStore) Settle(_ context.Context, _ int64, frozenMicro, actualMicro int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.balanceMicro += frozenMicro - actualMicro
	if s.balanceMicro < s.minObserved {
		s.minObserved = s.balanceMicro
	}
	return nil
}

func (s *atomicQuotaStore) snapshot() (balance, minObserved int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.balanceMicro, s.minObserved
}

type memLedgerRepo struct {
	mu      sync.Mutex
	entries []model.UsageLedger
}

func (r *memLedgerRepo) BatchInsertLedger(_ context.Context, entries []model.UsageLedger) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, entries...)
	return nil
}

func (r *memLedgerRepo) snapshot() (count int, totalCost int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		totalCost += e.CostMicro
	}
	return len(r.entries), totalCost
}

func newStressUpstream(chunkDelay time.Duration) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		for i := 0; i < 4; i++ {
			if r.Context().Err() != nil {
				return
			}
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"s1\",\"model\":\"gpt-4o\",\"choices\":[{\"delta\":{\"content\":\"chunk%d \"}}]}\n\n", i)
			flusher.Flush()
			if chunkDelay > 0 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(chunkDelay):
				}
			}
		}
		_, _ = w.Write([]byte("data: {\"id\":\"s1\",\"model\":\"gpt-4o\",\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		flusher.Flush()
	}))
}

func TestChatHandler_ConcurrencyStress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prevLogger)

	upstream := newStressUpstream(2 * time.Millisecond)
	defer upstream.Close()

	const (
		totalRequests  = 200
		initialBalance = int64(10_000_000)
	)
	quotaStore := newAtomicQuotaStore(initialBalance)
	ledgerRepo := &memLedgerRepo{}
	ledgerWorker := ledger.NewWorker(ledgerRepo, ledger.Config{
		BufferSize:    512,
		BatchSize:     32,
		FlushInterval: 10 * time.Millisecond,
	})

	cb := breaker.New(breaker.Config{FailureThreshold: 5, Cooldown: 10 * time.Second})
	sseProxy := proxy.NewFailoverSSEProxy([]string{upstream.URL}, cb)
	pricing := quota.Pricing{PromptMicroPerToken: 2, CompletionMicroPerToken: 5}
	h := handler.NewChatHandler(sseProxy, &allowAllLimiter{}, quotaStore, pricing, ledgerWorker)

	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(func(c *gin.Context) {
		c.Set(middleware.APIKeyContextKey, &model.ApiKeys{
			Id:           1,
			Status:       1,
			BalanceMicro: initialBalance,
			RpmLimit:     10000,
			TpmLimit:     10000000,
		})
		c.Next()
	})
	r.POST("/v1/chat/completions", h.ChatCompletions)

	gw := httptest.NewServer(r)
	defer gw.Close()

	client := &http.Client{Timeout: 10 * time.Second}
	body := []byte(`{"model":"gpt-4o","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"stress test message"}]}`)

	var (
		wg          sync.WaitGroup
		completedOK atomic.Int64
		canceled    atomic.Int64
		unexpected  atomic.Int64
	)

	for i := 0; i < totalRequests; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			shouldCancel := idx%10 < 3 // ~30% random disconnects
			reqCtx, cancel := context.WithCancel(context.Background())
			defer cancel()

			req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, gw.URL+"/v1/chat/completions", bytes.NewReader(body))
			if err != nil {
				unexpected.Add(1)
				return
			}
			req.Header.Set("Content-Type", "application/json")

			resp, err := client.Do(req)
			if err != nil {
				unexpected.Add(1)
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				unexpected.Add(1)
				return
			}

			scanner := bufio.NewScanner(resp.Body)
			lines := 0
			for scanner.Scan() {
				if strings.HasPrefix(scanner.Text(), "data:") {
					lines++
					if shouldCancel && lines == 1 {
						cancel()
						canceled.Add(1)
						return
					}
				}
			}
			if scanner.Err() != nil {
				unexpected.Add(1)
				return
			}
			completedOK.Add(1)
		}(i)
	}
	wg.Wait()

	// Give in-flight server handlers a brief moment to enqueue before draining worker.
	time.Sleep(30 * time.Millisecond)
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer closeCancel()
	if err := ledgerWorker.Close(closeCtx); err != nil {
		t.Fatalf("ledgerWorker.Close failed: %v", err)
	}

	if unexpected.Load() != 0 {
		t.Fatalf("unexpected failures = %d, want 0", unexpected.Load())
	}

	finalBalance, minObserved := quotaStore.snapshot()
	if minObserved < 0 || finalBalance < 0 {
		t.Fatalf("negative balance detected: minObserved=%d finalBalance=%d", minObserved, finalBalance)
	}

	ledgerCount, totalLedgerCost := ledgerRepo.snapshot()
	if ledgerCount != totalRequests {
		t.Fatalf("ledger count = %d, want %d (completed=%d canceled=%d)", ledgerCount, totalRequests, completedOK.Load(), canceled.Load())
	}

	expectedBalance := initialBalance - totalLedgerCost
	if finalBalance != expectedBalance {
		t.Fatalf("reconciliation mismatch: finalBalance=%d, initial(%d)-ledgerCost(%d)=%d",
			finalBalance, initialBalance, totalLedgerCost, expectedBalance)
	}
}

func BenchmarkGateway_SSEEndToEnd(b *testing.B) {
	gin.SetMode(gin.TestMode)
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prevLogger)

	upstream := newStressUpstream(0)
	defer upstream.Close()

	quotaStore := newAtomicQuotaStore(1_000_000_000)
	ledgerRepo := &memLedgerRepo{}
	ledgerWorker := ledger.NewWorker(ledgerRepo, ledger.Config{
		BufferSize:    4096,
		BatchSize:     64,
		FlushInterval: 10 * time.Millisecond,
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = ledgerWorker.Close(ctx)
	}()

	sseProxy := proxy.NewFailoverSSEProxy([]string{upstream.URL}, breaker.New(breaker.Config{}))
	pricing := quota.Pricing{PromptMicroPerToken: 2, CompletionMicroPerToken: 5}
	h := handler.NewChatHandler(sseProxy, &allowAllLimiter{}, quotaStore, pricing, ledgerWorker)

	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(func(c *gin.Context) {
		c.Set(middleware.APIKeyContextKey, &model.ApiKeys{
			Id:           1,
			Status:       1,
			BalanceMicro: 1_000_000_000,
			RpmLimit:     1_000_000,
			TpmLimit:     100_000_000,
		})
		c.Next()
	})
	r.POST("/v1/chat/completions", h.ChatCompletions)

	gw := httptest.NewServer(r)
	defer gw.Close()

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 256
	tr.MaxIdleConnsPerHost = 256
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	payload := []byte(`{"model":"gpt-4o","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"bench"}]}`)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	})
	b.StopTimer()
	if elapsed := b.Elapsed().Seconds(); elapsed > 0 {
		b.ReportMetric(float64(b.N)/elapsed, "req/s")
	}
}

func BenchmarkGateway_TTFTOverhead(b *testing.B) {
	gin.SetMode(gin.TestMode)
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prevLogger)

	upstream := newStressUpstream(0)
	defer upstream.Close()

	quotaStore := newAtomicQuotaStore(1_000_000_000)
	ledgerWorker := ledger.NewWorker(&memLedgerRepo{}, ledger.Config{BufferSize: 4096, BatchSize: 64, FlushInterval: 10 * time.Millisecond})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = ledgerWorker.Close(ctx)
	}()

	sseProxy := proxy.NewFailoverSSEProxy([]string{upstream.URL}, breaker.New(breaker.Config{}))
	h := handler.NewChatHandler(sseProxy, &allowAllLimiter{}, quotaStore, quota.Pricing{PromptMicroPerToken: 2, CompletionMicroPerToken: 5}, ledgerWorker)

	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(func(c *gin.Context) {
		c.Set(middleware.APIKeyContextKey, &model.ApiKeys{Id: 1, Status: 1, BalanceMicro: 1_000_000_000})
		c.Next()
	})
	r.POST("/v1/chat/completions", h.ChatCompletions)
	gw := httptest.NewServer(r)
	defer gw.Close()

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 64
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	payload := []byte(`{"model":"gpt-4o","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"ttft"}]}`)

	measureTTFT := func(url string) time.Duration {
		start := time.Now()
		req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "data:") {
				ttft := time.Since(start)
				_, _ = io.Copy(io.Discard, resp.Body)
				return ttft
			}
		}
		b.Fatal("no SSE data line received")
		return 0
	}

	var directTotal, gatewayTotal time.Duration
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		directTotal += measureTTFT(upstream.URL)
		gatewayTotal += measureTTFT(gw.URL + "/v1/chat/completions")
	}
	b.StopTimer()
	if b.N > 0 {
		directAvg := float64(directTotal.Nanoseconds()) / float64(b.N)
		gatewayAvg := float64(gatewayTotal.Nanoseconds()) / float64(b.N)
		b.ReportMetric(directAvg, "direct_ttft_ns")
		b.ReportMetric(gatewayAvg, "gateway_ttft_ns")
		b.ReportMetric(gatewayAvg-directAvg, "ttft_overhead_ns")
	}
}
