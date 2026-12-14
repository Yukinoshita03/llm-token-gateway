package quota

// Pricing 分别记录输入和输出每个 Token 的单价，单位为 micro USD。
type Pricing struct {
	PromptMicroPerToken     int64
	CompletionMicroPerToken int64
}

// CostMicro 按输入和输出用量计算费用，单位与 balance_micro 一致。
// 当前练习使用非负、乘加结果在 int64 范围内的 Mock 数据。
func (p Pricing) CostMicro(promptTokens, completionTokens int) int64 {
	return int64(promptTokens)*p.PromptMicroPerToken + int64(completionTokens)*p.CompletionMicroPerToken
}
