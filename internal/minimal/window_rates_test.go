package minimal_test

import (
	"os"
	"testing"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/minimal"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/rates"
)

// A model only the downloaded rate table knows must be sized by it, both
// for the session and for a model it moves to later.
func TestWindowFromTheRateTable(t *testing.T) {
	dir := t.TempDir()
	table := `{"mistral/mistral-5-flash":{"max_input_tokens":1048576,"max_output_tokens":256000,
		"input_cost_per_token":2.1e-07,"output_cost_per_token":6e-07}}`
	if err := os.WriteFile(rates.CachePath(dir), []byte(table), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Model: "mistralai/mistral-5-flash", RatesTable: rates.LoadLazy(dir)}
	ag, err := minimal.New(t.TempDir(), cfg, nil, nil, prompt.Override{}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := ag.Settings().ContextWindow; got != 1048576 {
		t.Errorf("session window = %d, want 1048576", got)
	}
	if got := ag.CompactThreshold(); got != 200_000 {
		t.Errorf("compaction threshold = %d, want 200000", got)
	}
	if got := ag.WindowOf("mistral-5-flash"); got != 0 {
		t.Errorf("WindowOf(bare name not in the table) = %d, want 0", got)
	}
}
