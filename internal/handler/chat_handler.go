package handler

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/Yukinoshita03/llm-token-gateway/internal/middleware"
	"github.com/Yukinoshita03/llm-token-gateway/internal/proxy"
	"github.com/gin-gonic/gin"
)

const maxChatRequestBytes = 4 << 20 // 4 MiB guard against oversized request bodies

type ChatHandler struct {
	sseProxy *proxy.SSEProxy
}

func NewChatHandler(sseProxy *proxy.SSEProxy) *ChatHandler {
	return &ChatHandler{sseProxy: sseProxy}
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
