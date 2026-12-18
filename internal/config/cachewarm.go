package config

import (
	"fmt"
	"strings"
	"time"
)

// DefaultCacheWarmingInterval is cache_warming_interval when unset
// (agent.DefaultCacheWarmInterval): a minute inside the five-minute
// lifetime of an Anthropic prompt cache entry.
const DefaultCacheWarmingInterval = 4 * time.Minute

// CacheWarmEvery is how often the cache is warmed while a tool runs, or 0
// when cache_warming is off. The interval must be a positive Go duration
// ("4m", "90s") or a bare number of seconds.
func (c *Config) CacheWarmEvery() (time.Duration, error) {
	if !c.CacheWarming || c.EffectiveCacheTTL() == "1h" {
		return 0, nil // a one-hour cache outlives any warm interval under it
	}
	if strings.TrimSpace(c.CacheWarmingInterval) == "" {
		return DefaultCacheWarmingInterval, nil
	}
	d, err := ParseAskWait("cache_warming_interval", c.CacheWarmingInterval, DefaultCacheWarmingInterval)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("cache_warming_interval %q: want a positive duration like 4m or 90s", c.CacheWarmingInterval)
	}
	return d, nil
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
