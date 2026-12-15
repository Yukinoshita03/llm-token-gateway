package proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/breaker"
	"github.com/gin-gonic/gin"
)

func sseOKHandler(content string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"gpt-4o\",\"choices\":[{\"delta\":{\"content\":\"" + content + "\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"gpt-4o\",\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":3}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}
}

func TestSSEProxy_FailoverAndCircuitRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var primaryHits atomic.Int32
	var primaryHealthy atomic.Bool

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if !primaryHealthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"primary overloaded"}`))
			return
		}
		sseOKHandler("from-primary")(w, r)
	}))
	defer primary.Close()

	var backupHits atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		sseOKHandler("from-backup")(w, r)
	}))
	defer backup.Close()

	now := time.Unix(1700000000, 0)
	cb := breaker.New(breaker.Config{
		FailureThreshold:  2,
		Cooldown:          10 * time.Second,
		HalfOpenMaxProbes: 1,
		Now:               func() time.Time { return now },
	})
	p := NewFailoverSSEProxy([]string{primary.URL, backup.URL}, cb)

	doProxy := func() (*httptest.ResponseRecorder, *StreamResult, error) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		raw := []byte(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req := &ChatCompletionRequest{
			Model:    "gpt-4o",
			Stream:   true,
			Messages: []ChatMessage{{Role: "user", Content: "hi"}},
		}
		res, err := p.ProxyStream(c, req, raw)
		return rec, res, err
	}

	// Request 1 & 2: primary returns 503 -> silently fails over to backup; primary hits=2 opens circuit.
	for i := 0; i < 2; i++ {
		rec, res, err := doProxy()
		if err != nil {
			t.Fatalf("req %d unexpected err: %v", i+1, err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("req %d status = %d, want 200", i+1, rec.Code)
		}
		if res.PromptTokens != 5 || res.CompletionTokens != 3 {
			t.Fatalf("req %d unexpected usage: %+v", i+1, res)
		}
	}
	if primaryHits.Load() != 2 || backupHits.Load() != 2 {
		t.Fatalf("hits after 2 failovers: primary=%d backup=%d, want 2/2", primaryHits.Load(), backupHits.Load())
	}
	if cb.State(primary.URL) != breaker.StateOpen {
		t.Fatalf("primary state = %v, want open", cb.State(primary.URL))
	}

	// Request 3: primary circuit is Open -> skipped without hitting primary.
	rec, _, err := doProxy()
	if err != nil {
		t.Fatalf("req 3 unexpected err: %v", err)
	}
	if rec.Code != http.StatusOK || primaryHits.Load() != 2 || backupHits.Load() != 3 {
		t.Fatalf("expected primary skip while open: primary=%d backup=%d code=%d", primaryHits.Load(), backupHits.Load(), rec.Code)
	}

	// Advance cooldown & restore primary health -> HalfOpen probe succeeds -> circuit closes.
	primaryHealthy.Store(true)
	now = now.Add(10 * time.Second)
	rec, _, err = doProxy()
	if err != nil {
		t.Fatalf("req 4 unexpected err: %v", err)
	}
	if rec.Code != http.StatusOK || primaryHits.Load() != 3 || backupHits.Load() != 3 {
		t.Fatalf("expected primary recovery: primary=%d backup=%d code=%d", primaryHits.Load(), backupHits.Load(), rec.Code)
	}
	if cb.State(primary.URL) != breaker.StateClosed {
		t.Fatalf("primary state after recovery = %v, want closed", cb.State(primary.URL))
	}
}

func TestSSEProxy_AllCircuitsOpenReturns503(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cb := breaker.New(breaker.Config{FailureThreshold: 1, Cooldown: time.Minute})
	cb.RecordFailure("http://dead-upstream")
	p := NewFailoverSSEProxy([]string{"http://dead-upstream"}, cb)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	_, err := p.ProxyStream(c, &ChatCompletionRequest{Model: "gpt-4o", Stream: true}, []byte(`{}`))
	if !errors.Is(err, ErrAllCircuitsOpen) {
		t.Fatalf("err = %v, want ErrAllCircuitsOpen", err)
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}
