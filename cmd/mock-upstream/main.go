package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
)

func main() {
	addr := strings.TrimSpace(os.Getenv("MOCK_UPSTREAM_ADDR"))
	if addr == "" {
		addr = ":9000"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", handleChatCompletions)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	slog.Info("mock SSE upstream listening", "addr", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		slog.Error("mock upstream exited", "err", err)
		os.Exit(1)
	}
}

func handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	// Fault injection for testing 429/5xx circuit breaker & error handling.
	if rawStatus := strings.TrimSpace(r.Header.Get("X-Mock-Status")); rawStatus != "" {
		if code, err := strconv.Atoi(rawStatus); err == nil && code >= 400 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = fmt.Fprintf(w, `{"error":"mock injected status %d"}`, code)
			return
		}
	}

	var req proxy.ChatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid json"}`, http.StatusBadRequest)
		return
	}
	if req.Model == "" {
		req.Model = "mock-gpt-4o"
	}

	// Configurable per-token delay (default 50ms) and token count (default 20).
	delayMs := parseIntHeader(r, "X-Mock-Delay-Ms", 50)
	tokenCount := parseIntHeader(r, "X-Mock-Tokens", 20)
	if req.MaxTokens > 0 && req.MaxTokens < tokenCount {
		tokenCount = req.MaxTokens
	}

	promptTokens := 0
	for _, m := range req.Messages {
		promptTokens += proxy.EstimateTokens(m.Content)
	}
	if promptTokens == 0 {
		promptTokens = 10
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, `{"error":"streaming unsupported"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	ctx := r.Context()
	ticker := time.NewTicker(time.Duration(delayMs) * time.Millisecond)
	defer ticker.Stop()

	for i := 1; i <= tokenCount; i++ {
		select {
		case <-ctx.Done():
			slog.Info("mock upstream detected client disconnect", "sent_tokens", i-1)
			return
		case <-ticker.C:
			chunk := map[string]any{
				"id":     "chatcmpl-mock",
				"object": "chat.completion.chunk",
				"model":  req.Model,
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"content": fmt.Sprintf("tok%d ", i),
						},
					},
				},
			}
			b, _ := json.Marshal(chunk)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}

	// Final usage chunk (matches OpenAI stream_options.include_usage=true).
	usageChunk := map[string]any{
		"id":      "chatcmpl-mock",
		"object":  "chat.completion.chunk",
		"model":   req.Model,
		"choices": []any{},
		"usage": proxy.Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: tokenCount,
			TotalTokens:      promptTokens + tokenCount,
		},
	}
	b, _ := json.Marshal(usageChunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func parseIntHeader(r *http.Request, key string, fallback int) int {
	raw := strings.TrimSpace(r.Header.Get(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}
