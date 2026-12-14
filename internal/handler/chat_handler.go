package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/middleware"
	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/Yukinoshita03/llm-token-gateway/internal/quota"
	"github.com/gin-gonic/gin"
)

const (
	maxChatRequestBytes = 4 << 20 // 4 MiB guard against oversized request bodies
	defaultMaxTokens    = 1024
	maxAllowedTokens    = 4096
	settleTimeout       = 3 * time.Second
)

type RateLimiter interface {
	Allow(ctx context.Context, keyID int64, rpmLimit, tpmLimit, estimatedTokens int) (bool, error)
}

type QuotaManager interface {
	PreFreeze(ctx context.Context, keyID, initialMicro, estimatedMicro int64) (bool, error)
	Settle(ctx context.Context, keyID, frozenMicro, actualMicro int64) error
}

type LedgerRecorder interface {
	Enqueue(entry model.UsageLedger) bool
}

type ChatHandler struct {
	limiter  RateLimiter
	quota    QuotaManager
	pricing  quota.Pricing
	ledger   LedgerRecorder
	sseProxy *proxy.SSEProxy
}

func NewChatHandler(
	sseProxy *proxy.SSEProxy,
	limiter RateLimiter,
	quotaManager QuotaManager,
	pricing quota.Pricing,
	ledgerRecorder LedgerRecorder,
) *ChatHandler {
	return &ChatHandler{
		sseProxy: sseProxy,
		limiter:  limiter,
		quota:    quotaManager,
		pricing:  pricing,
		ledger:   ledgerRecorder,
	}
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

	estimatedPromptTokens := 0
	for _, m := range req.Messages {
		estimatedPromptTokens += proxy.EstimateTokens(m.Content)
	}
	estimatedTokens := estimatedPromptTokens + req.MaxTokens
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

	frozenMicro := h.pricing.CostMicro(estimatedPromptTokens, req.MaxTokens)
	if h.quota != nil && frozenMicro > 0 {
		ok, err := h.quota.PreFreeze(c.Request.Context(), key.Id, key.BalanceMicro, frozenMicro)
		if err != nil {
			slog.Error("quota_prefreeze_failed", "request_id", middleware.GetRequestID(c), "key_id", key.Id, "err", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "quota service unavailable"})
			return
		}
		if !ok {
			c.JSON(http.StatusPaymentRequired, gin.H{"error": "insufficient balance"})
			return
		}
	}

	settle := func(actualMicro int64) {
		if h.quota == nil || frozenMicro <= 0 {
			return
		}
		// 客户端断连时 c.Request.Context() 已取消，必须脱离取消信号再给独立超时完成结算。
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), settleTimeout)
		defer cancel()
		if settleErr := h.quota.Settle(settleCtx, key.Id, frozenMicro, actualMicro); settleErr != nil {
			slog.Error("quota_settle_failed",
				"request_id", middleware.GetRequestID(c),
				"key_id", key.Id,
				"frozen_micro", frozenMicro,
				"actual_micro", actualMicro,
				"err", settleErr,
			)
		}
	}

	res, err := h.sseProxy.ProxyStream(c, &req, rawBody)
	if err != nil {
		settle(0)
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

	actualMicro := h.pricing.CostMicro(res.PromptTokens, res.CompletionTokens)
	settle(actualMicro)

	if h.ledger != nil {
		reqID := middleware.GetRequestID(c)
		if reqID == "" {
			slog.Warn("ledger_skipped_missing_request_id", "key_id", key.Id)
		} else {
			h.ledger.Enqueue(model.UsageLedger{
				RequestId:        reqID,
				ApiKeyId:         key.Id,
				Model:            res.Model,
				PromptTokens:     res.PromptTokens,
				CompletionTokens: res.CompletionTokens,
				CostMicro:        actualMicro,
			})
		}
	}

	slog.Info("chat_completion_stream",
		"request_id", middleware.GetRequestID(c),
		"model", res.Model,
		"prompt_tokens", res.PromptTokens,
		"completion_tokens", res.CompletionTokens,
		"frozen_micro", frozenMicro,
		"actual_micro", actualMicro,
		"disconnected", res.Disconnected,
		"ttft_ms", res.TTFT.Milliseconds(),
		"duration_ms", res.Duration.Milliseconds(),
	)
}
