package quota

import "testing"

func TestPricingCostMicro(t *testing.T) {
	p := Pricing{PromptMicroPerToken: 2, CompletionMicroPerToken: 5}
	for _, tc := range []struct {
		name               string
		prompt, completion int
		want               int64
	}{
		{"empty", 0, 0, 0},
		{"prompt_only", 10, 0, 20},
		{"completion_only", 0, 20, 100},
		{"estimated", 10, 100, 520},
		{"actual", 10, 20, 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.CostMicro(tc.prompt, tc.completion); got != tc.want {
				t.Errorf("CostMicro(%d, %d) = %d, want %d", tc.prompt, tc.completion, got, tc.want)
			}
		})
	}
}
