package proxy

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

type SSEProxy struct {
	upstreamURL string
	client      *http.Client
}

func NewSSEProxy(upstreamURL string) *SSEProxy {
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
		upstreamURL: upstreamURL,
		client: &http.Client{
			Transport: tr,
		},
	}
}
func (p *SSEProxy) ProxyStream(c *gin.Context, req *ChatCompletionRequest, rawBody []byte) (*StreamResult, error) {
	start := time.Now()
	upReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, p.upstreamURL, bytes.NewBuffer(rawBody))
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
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
		return nil, fmt.Errorf("do upstream request: %w", err)
	}
	defer resp.Body.Close()

	// 3. 上游返回非 200（如 429/500）：限长读出报错体原样回给客户端，并向上返回 error
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		c.Data(resp.StatusCode, "application/json", errBody)
		return nil, fmt.Errorf("upstream status %d: %s", resp.StatusCode, string(errBody))
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("straming unsupported")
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

	for scanner.Scan() {
		line := scanner.Bytes()

		// 这里先做第4步留空位：后续在这里解析 data: {...} 统计 Token 和 TTFT

		if _, err := c.Writer.Write(line); err != nil {
			break // 客户端写入失败（多半已断连），退出转发循环
		}
		if _, err := c.Writer.Write([]byte("\n")); err != nil {
			break
		}
		flusher.Flush()
	}

	// 如果是上游读取异常（且不是客户端主动断连导致的），把错误返回出去
	if err := scanner.Err(); err != nil && c.Request.Context().Err() == nil {
		return nil, fmt.Errorf("read upstream stream: %w", err)
	}

	return &StreamResult{
		Model:    req.Model,
		Duration: time.Since(start),
	}, nil
}
