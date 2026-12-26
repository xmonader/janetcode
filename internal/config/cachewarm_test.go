package config

import (
	"testing"
	"time"
)

func TestCacheTTL(t *testing.T) {
	if got := (&Config{}).CacheWarmEvery(); got != 4*time.Minute {
		t.Errorf("warm interval = %v", got)
	}
	if got := (&Config{CacheTTL: "1h"}).CacheWarmEvery(); got != 0 {
		t.Errorf("warmer must be skipped under 1h, got %v", got)
	}
	c := &Config{CacheTTL: "1h", Provider: "a", Providers: map[string]Provider{"a": {CacheTTL: "5m"}}}
	if c.EffectiveCacheTTL() != "5m" {
		t.Errorf("provider must win: %s", c.EffectiveCacheTTL())
	}
	if got := (&Config{Provider: "a", Providers: map[string]Provider{"a": {CacheTTL: "5m"}}, CacheTTL: "1h"}).CacheWarmEvery(); got != 4*time.Minute {
		t.Errorf("provider 5m re-enables warming, got %v", got)
	}
	if (&Config{}).EffectiveCacheTTL() != "5m" {
		t.Error("default")
	}
	for _, bad := range []*Config{{CacheTTL: "2h"}, {Providers: map[string]Provider{"a": {CacheTTL: "1d"}}}} {
		if bad.ValidateCacheTTL() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if (&Config{CacheTTL: "1h"}).ValidateCacheTTL() != nil {
		t.Error("1h refused")
	}
}
