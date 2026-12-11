package proxy_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func writeSSEChunk(w http.ResponseWriter, flusher http.Flusher, content string) {
	chunk := map[string]any{
		"id":     "chatcmpl-test",
		"object": "chat.completion.chunk",
		"model":  "mock-gpt-4o",
		"choices": []map[string]any{
			{
				"index": 0,
				"delta": map[string]any{"content": content},
			},
		},
	}
	b, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	flusher.Flush()
}

func TestSSEProxy_ZeroBufferStreamAndExactUsage(t *testing.T) {
	releaseSecond := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		writeSSEChunk(w, flusher, "hello ")
		<-releaseSecond
		writeSSEChunk(w, flusher, "world!")

		usageChunk := map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion.chunk",
			"model":   "mock-gpt-4o",
			"choices": []any{},
			"usage": proxy.Usage{
				PromptTokens:     12,
				CompletionTokens: 2,
				TotalTokens:      14,
			},
		}
		b, _ := json.Marshal(usageChunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer upstream.Close()

	p := proxy.NewSSEProxy(upstream.URL)
	var (
		mu     sync.Mutex
		gotRes *proxy.StreamResult
		gotErr error
	)
	doneCh := make(chan struct{})

	router := gin.New()
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		rawBody, _ := io.ReadAll(c.Request.Body)
		var req proxy.ChatCompletionRequest
		_ = json.Unmarshal(rawBody, &req)
		res, err := p.ProxyStream(c, &req, rawBody)
		mu.Lock()
		gotRes = res
		gotErr = err
		mu.Unlock()
		close(doneCh)
	})

	gateway := httptest.NewServer(router)
	defer gateway.Close()

	body := `{"model":"mock-gpt-4o","messages":[{"role":"user","content":"hi"}],"stream":true}`
	resp, err := http.Post(gateway.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post gateway: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Verify chunk 1 arrives BEFORE upstream is allowed to send chunk 2 (zero-buffer check).
	scanner := bufio.NewScanner(resp.Body)
	gotFirst := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "hello ") {
			gotFirst = true
			close(releaseSecond)
			break
		}
	}
	if !gotFirst {
		t.Fatal("did not receive first chunk before stream completion")
	}

	var rest strings.Builder
	for scanner.Scan() {
		rest.WriteString(scanner.Text())
		rest.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan rest: %v", err)
	}
	if !strings.Contains(rest.String(), "world!") || !strings.Contains(rest.String(), "[DONE]") {
		t.Fatalf("missing tail chunks or [DONE]: %s", rest.String())
	}

	<-doneCh
	mu.Lock()
	defer mu.Unlock()
	if gotErr != nil {
		t.Fatalf("unexpected proxy err: %v", gotErr)
	}
	if gotRes.Disconnected {
		t.Fatal("expected Disconnected=false")
	}
	if gotRes.PromptTokens != 12 || gotRes.CompletionTokens != 2 {
		t.Fatalf("unexpected tokens: %+v", gotRes)
	}
	if gotRes.Model != "mock-gpt-4o" {
		t.Fatalf("unexpected model: %s", gotRes.Model)
	}
}

func TestSSEProxy_ClientDisconnectCascadeAndFallbackTokens(t *testing.T) {
	var upstreamSent atomic.Int32
	upstreamCanceled := make(chan struct{})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		for i := 1; i <= 20; i++ {
			select {
			case <-r.Context().Done():
				close(upstreamCanceled)
				return
			default:
				writeSSEChunk(w, flusher, fmt.Sprintf("token%d ", i))
				upstreamSent.Store(int32(i))
				time.Sleep(25 * time.Millisecond)
			}
		}
	}))
	defer upstream.Close()

	p := proxy.NewSSEProxy(upstream.URL)
	var (
		mu     sync.Mutex
		gotRes *proxy.StreamResult
		gotErr error
	)
	doneCh := make(chan struct{})

	router := gin.New()
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		rawBody, _ := io.ReadAll(c.Request.Body)
		var req proxy.ChatCompletionRequest
		_ = json.Unmarshal(rawBody, &req)
		res, err := p.ProxyStream(c, &req, rawBody)
		mu.Lock()
		gotRes = res
		gotErr = err
		mu.Unlock()
		close(doneCh)
	})

	gateway := httptest.NewServer(router)
	defer gateway.Close()

	reqCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	body := `{"model":"mock-gpt-4o","messages":[{"role":"user","content":"please stream twenty tokens now"}],"stream":true}`
	httpReq, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, gateway.URL+"/v1/chat/completions", strings.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}

	// Read 3 data lines, then abort mid-stream just like clicking "Stop Generating".
	scanner := bufio.NewScanner(resp.Body)
	dataChunks := 0
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") {
			dataChunks++
			if dataChunks == 3 {
				cancel()
				resp.Body.Close()
				break
			}
		}
	}

	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not observe context cancellation after client disconnect")
	}

	<-doneCh
	mu.Lock()
	defer mu.Unlock()
	if gotErr != nil {
		t.Fatalf("expected nil error on graceful disconnect accounting, got %v", gotErr)
	}
	if !gotRes.Disconnected {
		t.Fatal("expected Disconnected=true")
	}
	if gotRes.PromptTokens <= 0 || gotRes.CompletionTokens <= 0 {
		t.Fatalf("expected positive fallback token counts, got %+v", gotRes)
	}
	if sent := upstreamSent.Load(); sent >= 20 {
		t.Fatalf("expected upstream to abort before sending all 20 tokens, sent=%d", sent)
	}
}

func TestSSEProxy_UpstreamErrorStatus(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limited"}`))
	}))
	defer upstream.Close()

	p := proxy.NewSSEProxy(upstream.URL)
	router := gin.New()
	var gotErr error
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		rawBody, _ := io.ReadAll(c.Request.Body)
		var req proxy.ChatCompletionRequest
		_ = json.Unmarshal(rawBody, &req)
		_, gotErr = p.ProxyStream(c, &req, rawBody)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "upstream status 429") {
		t.Fatalf("expected upstream status error, got %v", gotErr)
	}
}
