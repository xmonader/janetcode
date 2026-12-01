package openai

import (
	"encoding/json"
	"testing"
)

func TestDashScopeToolStream(t *testing.T) {
	const ds = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	for _, c := range []struct {
		base, model string
		tools, want bool
	}{
		{ds, "qwen3.8-max", true, true},
		{ds, "qwen3.8-max-2026-01-01", true, true},
		{ds, "dashscope/qwen4-max", true, true},
		{ds, "qwen3.7-plus", true, true},
		{ds, "qwen3.8-flash", true, true},
		{"https://token-plan.cn-beijing.maas.aliyuncs.com/v1", "qwen3.8-max", true, true},
		{ds, "qwen3.8-maxi", true, false},
		{ds, "qwen3-max", true, false},
		{ds, "qwen3.8-max", false, false},
		{"https://api.openai.com/v1", "qwen3.8-max", true, false},
		{"https://example.com/dashscope/v1", "qwen3.8-max", true, false},
	} {
		if got := dashScopeToolStream(c.base, c.model, c.tools); got != c.want {
			t.Errorf("dashScopeToolStream(%q, %q, %v) = %v, want %v", c.base, c.model, c.tools, got, c.want)
		}
	}
	on := true
	b, _ := json.Marshal(wireRequest{Model: "m", ToolStream: &on})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["tool_stream"] != true {
		t.Errorf("tool_stream missing from wire: %s", b)
	}
}
