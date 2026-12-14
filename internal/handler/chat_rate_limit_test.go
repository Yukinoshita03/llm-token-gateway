package handler_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/handler"
	"github.com/Yukinoshita03/llm-token-gateway/internal/middleware"
	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/Yukinoshita03/llm-token-gateway/internal/quota"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

type limiterFunc func(context.Context, int64, int, int, int) (bool, error)

func (f limiterFunc) Allow(ctx context.Context, id int64, rpm, tpm, tokens int) (bool, error) {
	return f(ctx, id, rpm, tpm, tokens)
}

const chatPath = "/v1/chat/completions"
const chatBody = `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`

func TestChatRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"denied", nil, 429},
		{"unavailable", errors.New("private Redis error"), 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("blocked request reached upstream")
			}))
			defer upstream.Close()
			calls := 0
			limiter := limiterFunc(func(ctx context.Context, id int64, rpm, tpm, tokens int) (bool, error) {
				calls++
				if id != 1 || rpm != 60 || tpm != 60000 || tokens != 1025 {
					t.Errorf("unexpected limiter arguments: %d %d %d %d", id, rpm, tpm, tokens)
				}
				return false, tc.err
			})
			router := gin.New()
			router.POST(chatPath, withTestAPIKey, handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), limiter, nil, quota.Pricing{}, nil).ChatCompletions)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(chatBody)))
			if calls != 1 || rec.Code != tc.status || strings.Contains(rec.Body.String(), "private Redis error") {
				t.Fatalf("calls=%d status=%d body=%s", calls, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestChatRateLimitRedis(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR to run Redis integration tests")
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	defer client.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	h := handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), quota.NewRateLimiter(client), nil, quota.Pricing{}, nil)
	for _, tc := range []struct {
		name           string
		rpm, tpm, want int
	}{
		{"allowed", 1, 1025, 200},
		{"rpm", 0, 1025, 429},
		{"tpm", 1, 1024, 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.POST(chatPath, func(c *gin.Context) {
				c.Set(middleware.APIKeyContextKey, &model.ApiKeys{Id: time.Now().UnixNano(), Status: 1, RpmLimit: tc.rpm, TpmLimit: tc.tpm})
			}, h.ChatCompletions)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, chatPath, strings.NewReader(chatBody)))
			if rec.Code != tc.want {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
