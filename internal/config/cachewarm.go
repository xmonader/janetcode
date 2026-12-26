package config

import (
	"fmt"
	"strings"
	"time"
)

// DefaultCacheWarmingInterval is how often the Anthropic prompt cache is
// warmed while a tool runs (agent.DefaultCacheWarmInterval): a minute
// inside the cache entry's five-minute lifetime.
const DefaultCacheWarmingInterval = 4 * time.Minute

// CacheWarmEvery is DefaultCacheWarmingInterval, or 0 under a one-hour
// cache_ttl, which outlives any warm interval.
func (c *Config) CacheWarmEvery() time.Duration {
	if c.EffectiveCacheTTL() == "1h" {
		return 0
	}
	return DefaultCacheWarmingInterval
}

func validCacheTTL(v string) bool { return v == "" || v == "5m" || v == "1h" }

// ValidateCacheTTL checks cache_ttl, global and per provider.
func (c *Config) ValidateCacheTTL() error {
	if !validCacheTTL(strings.TrimSpace(c.CacheTTL)) {
		return fmt.Errorf("cache_ttl %q: want 5m or 1h", c.CacheTTL)
	}
	for n, p := range c.Providers {
		if !validCacheTTL(strings.TrimSpace(p.CacheTTL)) {
			return fmt.Errorf("providers.%s.cache_ttl %q: want 5m or 1h", n, p.CacheTTL)
		}
	}
	return nil
}

// EffectiveCacheTTL is the active provider's cache_ttl, else the global
// one, else "5m".
func (c *Config) EffectiveCacheTTL() string {
	if p := c.Providers[c.Provider]; strings.TrimSpace(p.CacheTTL) != "" {
		return strings.TrimSpace(p.CacheTTL)
	}
	if v := strings.TrimSpace(c.CacheTTL); v != "" {
		return v
	}
	return "5m"
}
