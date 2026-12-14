package handler_test

import (
	"context"
	"encoding/json"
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

type allowAllLimiter struct{}

func (allowAllLimiter) Allow(context.Context, int64, int, int, int) (bool, error) {
	return true, nil
}

func withTestAPIKey(c *gin.Context) {
	c.Set(middleware.APIKeyContextKey, &model.ApiKeys{Id: 1, Status: 1, RpmLimit: 60, TpmLimit: 60000})
	c.Next()
}

func init() {
	gin.SetMode(gin.TestMode)
}

func TestChatHandler_MissingAPIKey(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request without an authenticated API key reached upstream")
	}))
	defer upstream.Close()

	router := gin.New()
	h := handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), allowAllLimiter{}, nil, quota.Pricing{}, nil)
	router.POST("/v1/chat/completions", h.ChatCompletions)

	body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestChatHandler_ValidationAndStreaming(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		chunk := `{"id":"c1","object":"chat.completion.chunk","model":"mock-gpt-4o","choices":[{"index":0,"delta":{"content":"ok"}}]}`
		usage := `{"id":"c1","object":"chat.completion.chunk","model":"mock-gpt-4o","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`
		_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", usage)
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer upstream.Close()

	r := gin.New()
	r.Use(middleware.RequestID(), middleware.Recovery())
	chatHandler := handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), allowAllLimiter{}, nil, quota.Pricing{}, nil)
	r.POST("/v1/chat/completions", withTestAPIKey, chatHandler.ChatCompletions)

	// 1. Invalid JSON -> 400
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{bad"))
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid json, got %d", rec.Code)
	}

	// 2. Empty messages -> 400
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[]}`))
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty messages, got %d", rec.Code)
	}

	// 3. Valid streaming request -> 200 + RequestID header + SSE stream
	rec = httptest.NewRecorder()
	payload, _ := json.Marshal(proxy.ChatCompletionRequest{
		Model:    "mock-gpt-4o",
		Messages: []proxy.ChatMessage{{Role: "user", Content: "ping"}},
		Stream:   true,
	})
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(payload)))
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Header().Get(middleware.RequestIDHeader) == "" {
		t.Fatal("expected X-Request-ID header on response")
	}
	if !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("expected SSE stream ending with [DONE], got %s", rec.Body.String())
	}
}

func TestChatHandler_MaxTokens(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		want        int
	}{
		{"missing", "", 1024},
		{"zero", `,"max_tokens":0`, 1024},
		{"minimum", `,"max_tokens":1`, 1},
		{"maximum", `,"max_tokens":4096`, 4096},
		{"negative", `,"max_tokens":-1`, 0},
		{"over_limit", `,"max_tokens":4097`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.want == 0 {
					t.Error("invalid request reached upstream")
				}
				var body struct {
					MaxTokens   int     `json:"max_tokens"`
					Temperature float64 `json:"temperature"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body.MaxTokens != tc.want || body.Temperature != 0.75 {
					t.Errorf("upstream received %+v, want max_tokens=%d and temperature=0.75", body, tc.want)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()
			router := gin.New()
			router.POST("/v1/chat/completions", withTestAPIKey, handler.NewChatHandler(proxy.NewSSEProxy(upstream.URL), allowAllLimiter{}, nil, quota.Pricing{}, nil).ChatCompletions)
			body := `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true,"temperature":0.75` + tc.field + "}"
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
			if tc.want == 0 {
				if rec.Code != http.StatusBadRequest {
					t.Errorf("want 400, got %d", rec.Code)
				}
			} else if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data: [DONE]") {
				t.Errorf("unexpected stream: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}
