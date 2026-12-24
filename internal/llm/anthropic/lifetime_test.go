package anthropic

import (
	"testing"
	"time"
)

func TestCacheLifetimeFollowsCacheTTL(t *testing.T) {
	for ttl, want := range map[string]time.Duration{"": 5 * time.Minute, "5m": 5 * time.Minute, "1h": time.Hour} {
		if got := (&Provider{cfg: Config{CacheTTL: ttl}}).CacheLifetime(); got != want {
			t.Errorf("cache_ttl %q: %v, want %v", ttl, got, want)
		}
	}
}

// Another vendor's server that speaks this API keeps its cache for a time
// of its own, so an expiry is not claimed there after five minutes.
func TestCacheLifetimeElsewhereIsNotAnthropics(t *testing.T) {
	for base, want := range map[string]time.Duration{
		"": 5 * time.Minute, "https://api.anthropic.com": 5 * time.Minute,
		"https://api.deepseek.com/anthropic": time.Hour, "http://127.0.0.1:8080": time.Hour,
	} {
		if got := (&Provider{cfg: Config{BaseURL: base}}).CacheLifetime(); got != want {
			t.Errorf("%q: %v, want %v", base, got, want)
		}
	}
}
