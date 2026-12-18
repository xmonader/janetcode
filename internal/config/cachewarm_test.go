package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCacheWarmEvery(t *testing.T) {
	for _, tc := range []struct {
		c    Config
		want time.Duration
		bad  bool
	}{
		{Config{}, 0, false},
		{Config{CacheWarmingInterval: "1m"}, 0, false}, // off wins
		{Config{CacheWarming: true}, 4 * time.Minute, false},
		{Config{CacheWarming: true, CacheWarmingInterval: "90s"}, 90 * time.Second, false},
		{Config{CacheWarming: true, CacheWarmingInterval: "0"}, 0, true},
		{Config{CacheWarming: true, CacheWarmingInterval: "soon"}, 0, true},
	} {
		got, err := tc.c.CacheWarmEvery()
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("%+v: got %v, %v", tc.c, got, err)
		}
	}
}

func TestBadCacheWarmingIntervalRefusedAtLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"cache_warming":true,"cache_warming_interval":"never"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := load(p, env(map[string]string{"ANTHROPIC_API_KEY": "k"}), Overrides{})
	if !errors.Is(err, ErrBadConfig) || !strings.Contains(err.Error(), "cache_warming_interval") {
		t.Fatalf("load: %v", err)
	}
}

func TestCacheTTL(t *testing.T) {
	if got, _ := (&Config{CacheWarming: true, CacheTTL: "1h"}).CacheWarmEvery(); got != 0 {
		t.Errorf("warmer must be skipped under 1h, got %v", got)
	}
	c := &Config{CacheTTL: "1h", Provider: "a", Providers: map[string]Provider{"a": {CacheTTL: "5m"}}}
	if c.EffectiveCacheTTL() != "5m" {
		t.Errorf("provider must win: %s", c.EffectiveCacheTTL())
	}
	if got, _ := (&Config{CacheWarming: true, Provider: "a", Providers: map[string]Provider{"a": {CacheTTL: "5m"}}, CacheTTL: "1h"}).CacheWarmEvery(); got != 4*time.Minute {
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
