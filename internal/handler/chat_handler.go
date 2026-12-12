package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/Yukinoshita03/llm-token-gateway/internal/middleware"
	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/gin-gonic/gin"
)

const (
	maxChatRequestBytes = 4 << 20 // 4 MiB guard against oversized request bodies
	defaultMaxTokens    = 1024
	maxAllowedTokens    = 4096
)

type RateLimiter interface {
	Allow(ctx context.Context, keyID int64, rpmLimit, tpmLimit, estimatedTokens int) (bool, error)
}

type ChatHandler struct {
	limiter  RateLimiter
	sseProxy *proxy.SSEProxy
}

func NewChatHandler(sseProxy *proxy.SSEProxy, limiter RateLimiter) *ChatHandler {
	return &ChatHandler{sseProxy: sseProxy, limiter: limiter}
}

func (h *ChatHandler) ChatCompletions(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxChatRequestBytes)
	rawBody, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read request body"})
		return
	}

	var req proxy.ChatCompletionRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json request"})
		return
	}
	if len(req.Messages) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "messages must not be empty"})
		return
	}

	if req.MaxTokens < 0 || req.MaxTokens > maxAllowedTokens {
		c.JSON(http.StatusBadRequest, gin.H{"error": "max_tokens must be between 0 and 4096"})
		return
	}
	if req.MaxTokens == 0 {
		req.MaxTokens = defaultMaxTokens

		// 代理转发 rawBody。只补 max_tokens，保留请求结构体未声明的上游参数。
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawBody, &fields); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json request"})
			return
		}
		fields["max_tokens"] = json.RawMessage(strconv.Itoa(req.MaxTokens))
		rawBody, err = json.Marshal(fields)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encode upstream request"})
			return
		}
	}

	key, ok := middleware.GetAPIKey(c)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "missing authenticated API key"})
		return
	}

	estimatedTokens := proxy.EstimateRequestTokens(&req)
	allowed, err := h.limiter.Allow(c.Request.Context(), key.Id, key.RpmLimit, key.TpmLimit, estimatedTokens)
	if err != nil {
		slog.Error("rate_limit_failed", "request_id", middleware.GetRequestID(c), "err", err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "rate limiter unavailable"})
		return
	}
	if !allowed {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate limit exceeded"})
		return
	}

	res, err := h.sseProxy.ProxyStream(c, &req, rawBody)
	if err != nil {
		slog.Warn("chat_completion_failed",
			"request_id", middleware.GetRequestID(c),
			"model", req.Model,
			"err", err,
		)
		if !c.Writer.Written() {
			c.JSON(http.StatusBadGateway, gin.H{
				"error":      "upstream request failed",
				"request_id": middleware.GetRequestID(c),
			})
		}
		return
	}

	slog.Info("chat_completion_stream",
		"request_id", middleware.GetRequestID(c),
		"model", res.Model,
		"prompt_tokens", res.PromptTokens,
		"completion_tokens", res.CompletionTokens,
		"disconnected", res.Disconnected,
		"ttft_ms", res.TTFT.Milliseconds(),
		"duration_ms", res.Duration.Milliseconds(),
	)
}
