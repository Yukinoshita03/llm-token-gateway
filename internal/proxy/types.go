package proxy

import (
	"strings"
	"time"
)

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// 请求结构体
type ChatCompletionRequest struct {
	Model     string        `json:"model"`
	Messages  []ChatMessage `json:"messages"`
	MaxTokens int           `json:"max_tokens,omitempty"`
	Stream    bool          `json:"stream,omitempty"`
}

// chunk的子结构体
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// 大模型返回的chunk
type ChatCompletionChunk struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Model   string `json:"model"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role    string `json:"role,omitempty"`
			Content string `json:"content,omitempty"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason,omitempty"`
	} `json:"choices"`
	Usage *Usage `json:"usage,omitempty"`
}
type StreamResult struct {
	Model            string        `json:"model"`
	PromptTokens     int           `json:"prompt_tokens"`
	CompletionTokens int           `json:"completion_tokens"`
	Disconnected     bool          `json:"disconnected"`
	TTFT             time.Duration `json:"ttft"`
	Duration         time.Duration `json:"duration"`
}

func EstimateTokens(text string) int {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	n := len([]rune(text)) / 4 // 转 []rune 按字符数算，防中文 UTF-8 多算 3 倍
	if n < 1 {
		return 1
	}
	return n
}
func EstimateRequestTokens(req *ChatCompletionRequest) int {
	total := 0
	// 1. 遍历 req.Messages
	for _, e := range req.Messages {
		total += EstimateTokens(e.Content)
	}
	// 2. 调用 EstimateTokens() 累加每条消息的 Content

	// 3. 加上 req.MaxTokens
	total += req.MaxTokens
	return total
}
