package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Yukinoshita03/llm-token-gateway/internal/breaker"
	"github.com/gin-gonic/gin"
)

// ErrAllCircuitsOpen indicates every configured upstream is currently open-circuited.
var ErrAllCircuitsOpen = errors.New("all upstream circuits open")

type SSEProxy struct {
	upstreams []string
	breaker   *breaker.CircuitBreaker
	client    *http.Client
}

func NewSSEProxy(upstreamURL string) *SSEProxy {
	return NewFailoverSSEProxy([]string{upstreamURL}, nil)
}

// NewFailoverSSEProxy creates an SSEProxy supporting ordered failover across multiple upstreams with a circuit breaker.
func NewFailoverSSEProxy(upstreamURLs []string, br *breaker.CircuitBreaker) *SSEProxy {
	clean := make([]string, 0, len(upstreamURLs))
	for _, u := range upstreamURLs {
		if trimmed := strings.TrimSpace(u); trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 200
	tr.MaxIdleConnsPerHost = 100
	tr.IdleConnTimeout = 90 * time.Second

	// ★ 3. 建连和等首包头单独设超时，防止上游挂死把请求永久拖住
	tr.DialContext = (&net.Dialer{
		Timeout:   5 * time.Second, // TCP 建连最多等 5s（默认 30s 太慢）
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.ResponseHeaderTimeout = 30 * time.Second // 上游最多 30s 必须吐回首个响应头

	return &SSEProxy{
		upstreams: clean,
		breaker:   br,
		client: &http.Client{
			Transport: tr,
			Timeout:   0, // 流式对话不能设总超时，由 ResponseHeaderTimeout + Request.Context 控制
		},
	}
}

func (p *SSEProxy) recordSuccess(target string) {
	if p.breaker != nil {
		p.breaker.RecordSuccess(target)
	}
}

func (p *SSEProxy) recordFailure(target string) {
	if p.breaker != nil {
		p.breaker.RecordFailure(target)
	}
}

func isUpstreamHealthFailure(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError
}

func (p *SSEProxy) ProxyStream(c *gin.Context, req *ChatCompletionRequest, rawBody []byte) (*StreamResult, error) {
	candidates := make([]string, 0, len(p.upstreams))
	for _, u := range p.upstreams {
		if p.breaker == nil || p.breaker.Allow(u) {
			candidates = append(candidates, u)
		}
	}
	if len(candidates) == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": ErrAllCircuitsOpen.Error()})
		return nil, ErrAllCircuitsOpen
	}

	var lastErr error
	for i, targetURL := range candidates {
		isLast := i == len(candidates)-1
		res, retryable, err := p.proxyAttempt(c, targetURL, req, rawBody, isLast)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable || isLast || c.Request.Context().Err() != nil {
			return nil, err
		}
		slog.Warn("upstream_failover", "failed_upstream", targetURL, "next_upstream", candidates[i+1], "err", err)
	}
	return nil, lastErr
}

func (p *SSEProxy) proxyAttempt(c *gin.Context, targetURL string, req *ChatCompletionRequest, rawBody []byte, isLast bool) (*StreamResult, bool, error) {
	start := time.Now()
	upReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, targetURL, bytes.NewReader(rawBody))
	if err != nil {
		return nil, false, fmt.Errorf("build upstream request: %w", err)
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Accept", "text/event-stream")
	// 透传本地 Mock 测试头，方便 curl 注入 429/500 故障或调延迟
	for _, h := range []string{"X-Mock-Status", "X-Mock-Delay-Ms", "X-Mock-Tokens"} {
		if v := c.GetHeader(h); v != "" {
			upReq.Header.Set(h, v)
		}
	}
	resp, err := p.client.Do(upReq)
	if err != nil {
		if c.Request.Context().Err() == nil {
			p.recordFailure(targetURL)
		}
		return nil, c.Request.Context().Err() == nil, fmt.Errorf("do upstream request: %w", err)
	}
	defer resp.Body.Close()

	// 3. 上游返回非 200：429/5xx 触发熔断计数并在有备用节点时静默切换，否则原样回传报错体
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		healthFailure := isUpstreamHealthFailure(resp.StatusCode)
		if healthFailure {
			p.recordFailure(targetURL)
		}
		if !healthFailure || isLast {
			c.Data(resp.StatusCode, "application/json", errBody)
		}
		return nil, healthFailure, fmt.Errorf("upstream status %d: %s", resp.StatusCode, string(errBody))
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return nil, false, fmt.Errorf("streaming unsupported")
	}
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // 防止前置 Nginx 把流式响应攒缓冲
	c.Status(http.StatusOK)
	flusher.Flush()
	// 5. 零缓冲逐行透传（Scanner 读一行 -> 补回 \n 写给客户端 -> 立刻 Flush）
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024) // 扩容到 1MB，防止长 chunk 触发 ErrTooLong

	res := &StreamResult{Model: req.Model}
	var generated strings.Builder
	var gotFirstChunk, gotUsage bool
	var writeErr error

	for scanner.Scan() {
		line := scanner.Bytes()

		// ① 先零缓冲推给客户端（不让 JSON 解析拖慢首字延迟）
		if _, writeErr = c.Writer.Write(line); writeErr != nil {
			break // 客户端写入失败（多半已断连），退出转发循环
		}
		if _, writeErr = c.Writer.Write([]byte("\n")); writeErr != nil {
			break
		}
		flusher.Flush()

		// ② 再拆 data: {...} 行，统计 TTFT、输出文本和官方 Usage
		if bytes.HasPrefix(line, []byte("data:")) {
			payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
			if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
				continue
			}
			if !gotFirstChunk {
				gotFirstChunk = true
				res.TTFT = time.Since(start)
			}

			var chunk ChatCompletionChunk
			if err := json.Unmarshal(payload, &chunk); err == nil {
				if res.Model == "" && chunk.Model != "" {
					res.Model = chunk.Model
				}
				if chunk.Usage != nil {
					res.PromptTokens = chunk.Usage.PromptTokens
					res.CompletionTokens = chunk.Usage.CompletionTokens
					gotUsage = true
				} else if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
					generated.WriteString(chunk.Choices[0].Delta.Content)
				}
			}
		}
	}

	if writeErr != nil || c.Request.Context().Err() != nil {
		res.Disconnected = true
	}

	// 只有“既不是客户断连、上游读取又真报错了”才返回 error
	if err := scanner.Err(); err != nil && !res.Disconnected {
		p.recordFailure(targetURL)
		return nil, false, fmt.Errorf("read upstream stream: %w", err)
	}

	p.recordSuccess(targetURL)

	// ③ 如果没收到上游最后的 usage（比如半路断连了），用 EstimateTokens 兜底算账
	if !gotUsage {
		for _, m := range req.Messages {
			res.PromptTokens += EstimateTokens(m.Content)
		}
		if generated.Len() > 0 {
			res.CompletionTokens = EstimateTokens(generated.String())
		}
	}
	res.Duration = time.Since(start)

	return res, false, nil
}
