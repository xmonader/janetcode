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
	if !c.CacheWarming {
		return 0, nil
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
