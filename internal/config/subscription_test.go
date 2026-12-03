package config

import "testing"

func TestSubscriptionPresets(t *testing.T) {
	want := map[string]bool{"zai-coding-plan": true, "dashscope-coding": true, "opencode-go": true}
	for _, p := range Presets {
		if p.Subscription != want[p.Name] {
			t.Errorf("preset %s: Subscription = %v", p.Name, p.Subscription)
		}
	}
}

// The model decides the provider (RouteFor), and the provider decides
// whether the model is on a flat-rate plan: a session on a coding plan
// that routes one call to a metered provider must not call that call
// a subscription.
func TestSubscriptionForFollowsTheModelsProvider(t *testing.T) {
	c := routeConfig()
	c.Providers["mine"] = Provider{Type: "openai", BaseURL: "https://coding-intl.dashscope.aliyuncs.com/v1/"}
	c.Routes["custom-model"] = "mine"
	for _, tc := range []struct {
		model string
		want  bool
		why   string
	}{
		{"qwen3.7-plus", true, "the session model on a coding plan"},
		{"", true, "no model means the active provider"},
		{"glm-5", false, "routed to the metered zhipu provider"},
		{"house-large", false, "a custom provider is metered"},
		{"custom-model", true, "a custom entry on a coding plan's endpoint"},
	} {
		if got := c.SubscriptionFor(tc.model); got != tc.want {
			t.Errorf("SubscriptionFor(%q) = %v, want %v (%s)", tc.model, got, tc.want, tc.why)
		}
	}
	if (&Config{}).SubscriptionFor("anything") {
		t.Error("a config with no provider is on a subscription")
	}
}
