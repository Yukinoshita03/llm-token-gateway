package handler_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Yukinoshita03/llm-token-gateway/internal/handler"
	"github.com/Yukinoshita03/llm-token-gateway/internal/middleware"
	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/Yukinoshita03/llm-token-gateway/internal/quota"
	"github.com/gin-gonic/gin"
)

type stubQuotaManager struct {
	preFreezeFn func(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error)
	settleFn    func(ctx context.Context, keyID, frozenMicro, actualMicro int64) error
}

func (s *stubQuotaManager) PreFreeze(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error) {
	return s.preFreezeFn(ctx, keyID, initialMicro, estimatedMicro)
}

func (s *stubQuotaManager) Settle(ctx context.Context, keyID, frozenMicro, actualMicro int64) error {
	if s.settleFn == nil {
		return nil
	}
	return s.settleFn(ctx, keyID, frozenMicro, actualMicro)
}

type stubLedgerRecorder struct {
	entries []model.UsageLedger
}

func (s *stubLedgerRecorder) Enqueue(entry model.UsageLedger) bool {
	s.entries = append(s.entries, entry)
	return true
}

func withBalanceAPIKey(balanceMicro int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(middleware.APIKeyContextKey, &model.ApiKeys{
			Id:           42,
			Status:       1,
			BalanceMicro: balanceMicro,
			RpmLimit:     60,
			TpmLimit:     60000,
		})
		c.Next()
	}
}

func TestChatQuota_PreFreezeBlockedAndUnavailable(t *testing.T) {
	pricing := quota.Pricing{PromptMicroPerToken: 2, CompletionMicroPerToken: 5}
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"insufficient_balance", nil, http.StatusPaymentRequired},
		{"quota_unavailable", errors.New("private redis quota err"), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("blocked request reached upstream")
			}))
			defer upstream.Close()

			settleCalled := false
			qm := &stubQuotaManager{
				preFreezeFn: func(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error) {
					// "hi" -> 1 prompt token, default max_tokens=1024 -> 1*2 + 1024*5 = 5122
					if keyID != 42 || initialMicro != 1000 || estimatedMicro != 5122 {
						t.Errorf("unexpected PreFreeze args: key=%d init=%d est=%d", keyID, initialMicro, estimatedMicro)
					}
					return false, tc.err
				},
				settleFn: func(ctx context.Context, keyID, frozenMicro, actualMicro int64) error {
					settleCalled = true
					return nil
				},
			}

			router := gin.New()
			h := handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), allowAllLimiter{}, qm, pricing, nil)
			router.POST(chatPath, withBalanceAPIKey(1000), h.ChatCompletions)

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(chatBody)))
			if rec.Code != tc.status || settleCalled || strings.Contains(rec.Body.String(), "private redis quota err") {
				t.Fatalf("status=%d settleCalled=%t body=%s", rec.Code, settleCalled, rec.Body.String())
			}
		})
	}
}

func TestChatQuota_SettleExactAndUpstreamError(t *testing.T) {
	pricing := quota.Pricing{PromptMicroPerToken: 2, CompletionMicroPerToken: 5}

	t.Run("normal_stream_settles_actual_usage", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			usage := `{"id":"c1","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", usage)
		}))
		defer upstream.Close()

		var gotKey, gotFrozen, gotActual int64
		qm := &stubQuotaManager{
			preFreezeFn: func(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error) {
				return true, nil
			},
			settleFn: func(ctx context.Context, keyID, frozenMicro, actualMicro int64) error {
				gotKey, gotFrozen, gotActual = keyID, frozenMicro, actualMicro
				return nil
			},
		}

		ledgerRec := &stubLedgerRecorder{}
		router := gin.New()
		router.Use(middleware.RequestID())
		h := handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), allowAllLimiter{}, qm, pricing, ledgerRec)
		router.POST(chatPath, withBalanceAPIKey(10000), h.ChatCompletions)

		req := httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(chatBody))
		req.Header.Set(middleware.RequestIDHeader, "req-normal-1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
		}
		// frozen: 1*2 + 1024*5 = 5122; actual: 10*2 + 20*5 = 120
		if gotKey != 42 || gotFrozen != 5122 || gotActual != 120 {
			t.Fatalf("settle got (%d, %d, %d), want (42, 5122, 120)", gotKey, gotFrozen, gotActual)
		}
		if len(ledgerRec.entries) != 1 {
			t.Fatalf("ledger entries=%d, want 1", len(ledgerRec.entries))
		}
		e := ledgerRec.entries[0]
		if e.RequestId != "req-normal-1" || e.ApiKeyId != 42 || e.Model != "m" || e.PromptTokens != 10 || e.CompletionTokens != 20 || e.CostMicro != 120 {
			t.Fatalf("unexpected ledger entry: %+v", e)
		}
	})

	t.Run("upstream_error_refunds_full_frozen_amount", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
		}))
		defer upstream.Close()

		var gotFrozen, gotActual int64
		settled := false
		qm := &stubQuotaManager{
			preFreezeFn: func(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error) {
				return true, nil
			},
			settleFn: func(ctx context.Context, keyID, frozenMicro, actualMicro int64) error {
				settled = true
				gotFrozen, gotActual = frozenMicro, actualMicro
				return nil
			},
		}

		ledgerRec := &stubLedgerRecorder{}
		router := gin.New()
		router.Use(middleware.RequestID())
		h := handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), allowAllLimiter{}, qm, pricing, ledgerRec)
		router.POST(chatPath, withBalanceAPIKey(10000), h.ChatCompletions)

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(chatBody)))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("want 500, got %d", rec.Code)
		}
		if !settled || gotFrozen != 5122 || gotActual != 0 || len(ledgerRec.entries) != 0 {
			t.Fatalf("settled=%t frozen=%d actual=%d ledger=%d, want true, 5122, 0, 0", settled, gotFrozen, gotActual, len(ledgerRec.entries))
		}
	})

	t.Run("client_disconnect_settles_with_uncanceled_context", func(t *testing.T) {
		reqCtx, cancelReq := context.WithCancel(t.Context())
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			chunk := `{"id":"c1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"abcdefgh"}}]}`
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			flusher.Flush()
			<-r.Context().Done()
		}))
		defer upstream.Close()

		settled := false
		var settleCtxErr error
		var gotActual int64
		qm := &stubQuotaManager{
			preFreezeFn: func(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error) {
				return true, nil
			},
			settleFn: func(ctx context.Context, keyID, frozenMicro, actualMicro int64) error {
				settled = true
				settleCtxErr = ctx.Err()
				gotActual = actualMicro
				return nil
			},
		}

		ledgerRec := &stubLedgerRecorder{}
		router := gin.New()
		router.Use(middleware.RequestID())
		h := handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), allowAllLimiter{}, qm, pricing, ledgerRec)
		router.POST(chatPath, withBalanceAPIKey(10000), h.ChatCompletions)

		req := httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(chatBody)).WithContext(reqCtx)
		req.Header.Set(middleware.RequestIDHeader, "req-disc-1")
		rec := &cancelAfterWriteRecorder{ResponseRecorder: httptest.NewRecorder(), needle: "abcdefgh", cancel: cancelReq}
		router.ServeHTTP(rec, req)

		// "hi" -> 1 prompt token; "abcdefgh" -> 8/4 = 2 completion tokens -> 1*2 + 2*5 = 12
		if !settled || settleCtxErr != nil || gotActual != 12 {
			t.Fatalf("settled=%t settleCtxErr=%v actual=%d, want true, nil, 12", settled, settleCtxErr, gotActual)
		}
		if len(ledgerRec.entries) != 1 || ledgerRec.entries[0].RequestId != "req-disc-1" || ledgerRec.entries[0].CostMicro != 12 {
			t.Fatalf("unexpected disconnect ledger entries: %+v", ledgerRec.entries)
		}
	})
}

type cancelAfterWriteRecorder struct {
	*httptest.ResponseRecorder
	needle string
	cancel context.CancelFunc
}

func (r *cancelAfterWriteRecorder) Write(p []byte) (int, error) {
	n, err := r.ResponseRecorder.Write(p)
	if strings.Contains(string(p), r.needle) {
		r.cancel()
	}
	return n, err
}
