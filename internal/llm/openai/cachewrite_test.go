package openai

import (
	"encoding/json"
	"testing"
)

func TestUsageReadsCacheWriteTokens(t *testing.T) {
	var u wireUsage
	raw := `{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":30,"cache_write_tokens":50}}`
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatal(err)
	}
	got := usageOf(&u)
	if got.CacheReadTokens != 30 || got.CacheWriteTokens != 50 || got.InputTokens != 20 || got.OutputTokens != 5 {
		t.Fatalf("usage = %+v", got)
	}
	u = wireUsage{}
	if err := json.Unmarshal([]byte(`{"prompt_tokens":100,"prompt_tokens_details":{"cache_write_tokens":40}}`), &u); err != nil {
		t.Fatal(err)
	}
	if got := usageOf(&u); got.CacheWriteTokens != 40 || got.InputTokens != 60 {
		t.Fatalf("write-only usage = %+v", got)
	}
}
