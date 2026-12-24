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
