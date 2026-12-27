package rates

import "testing"

func TestWindowFor(t *testing.T) {
	tb, err := Parse([]byte(`{
		"sample_spec": {"max_input_tokens": "the window, as a string"},
		"mistral/mistral-5-flash": {"max_input_tokens": 1048576, "input_cost_per_token": 1e-07},
		"openrouter/acme/exact": {"max_input_tokens": 500000},
		"acme/exact": {"input_cost_per_token": 1e-07},
		"openai/shared": {"max_input_tokens": 400000},
		"mistral/shared": {"max_input_tokens": 32000},
		"free": {"max_input_tokens": 64000},
		"Cased": {"max_input_tokens": 9000},
		"cased": {"max_input_tokens": 8000},
		"str": {"max_input_tokens": "1048576", "input_cost_per_token": 1e-07},
		"zero": {"max_input_tokens": 0, "input_cost_per_token": 1e-07},
		"neg": {"max_input_tokens": -5, "input_cost_per_token": 1e-07},
		"null": {"max_input_tokens": null, "input_cost_per_token": 1e-07},
		"huge": {"max_input_tokens": 1e300, "input_cost_per_token": 1e-07},
		"obj": {"max_input_tokens": {"a": 1}, "input_cost_per_token": 1e-07}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]int{
		"mistralai/mistral-5-flash": 1048576,
		"acme/exact":                500000, // the exact openrouter name
		"vendor/shared":             32000,  // loose matches disagree
		"openai/shared":             400000,
		"free":                      64000, // unpriced
		"cased":                     8000,
		"str":                       0,
		"zero":                      0,
		"neg":                       0,
		"null":                      0,
		"huge":                      0,
		"obj":                       0,
		"unknown/model":             0,
		"":                          0,
	} {
		if got := tb.WindowFor(model); got != want {
			t.Errorf("WindowFor(%q) = %d, want %d", model, got, want)
		}
	}
	for _, m := range []string{"str", "zero", "neg", "null", "huge", "obj"} {
		if tb.PriceFor(m) == nil {
			t.Errorf("%s lost its price over a bad window", m)
		}
	}
	if tb.PriceFor("free") != nil {
		t.Error("a window alone priced a model")
	}
	if (*Table)(nil).WindowFor("m") != 0 {
		t.Error("nil table has a window")
	}
}

// One entry with a mistyped rate takes the per-entry decode, which must
// keep the other windows.
func TestWindowSurvivesMalformedEntry(t *testing.T) {
	tb, err := Parse([]byte(`{"bad": {"input_cost_per_token": "x"}, "worse": 7,
		"ok": {"max_input_tokens": 1000, "input_cost_per_token": 1e-07}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := tb.WindowFor("ok"); got != 1000 {
		t.Errorf("WindowFor(ok) = %d, want 1000", got)
	}
}
