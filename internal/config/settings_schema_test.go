package config

import (
	"fmt"
	"testing"
)

func settingByKey(t *testing.T, cfg *Config) map[string]Setting {
	t.Helper()
	out := map[string]Setting{}
	for _, s := range Settings(cfg) {
		out[s.Key] = s
	}
	return out
}

// Every settable key is described once, in SettableKeys order, so a form
// built from Settings shows exactly what /config accepts.
func TestSettingsCoverEverySettableKey(t *testing.T) {
	got := Settings(nil)
	if len(got) != len(SettableKeys) {
		t.Fatalf("%d settings for %d settable keys", len(got), len(SettableKeys))
	}
	for i, s := range got {
		if s.Key != SettableKeys[i] {
			t.Fatalf("settings[%d] is %q, SettableKeys[%d] is %q", i, s.Key, i, SettableKeys[i])
		}
	}
}

func TestSettingKinds(t *testing.T) {
	by := settingByKey(t, nil)
	for key, want := range map[string]SettingKind{
		"auto_approve": SettingBool, "show_thinking": SettingBool, "decisions.enabled": SettingBool,
		"effort": SettingEnum, "sandbox": SettingEnum, "advisor_mode": SettingEnum, "theme": SettingEnum,
		"decisions.endpoint": SettingEnum,
		"max_tokens":         SettingNumber, "compact_at": SettingNumber, "spend.daily_usd": SettingNumber,
		"model": SettingText, "language": SettingText, "route_cheap": SettingText,
	} {
		if got := by[key].Kind; got != want {
			t.Errorf("%s: kind %v, want %v", key, got, want)
		}
	}
	// Where the setter takes "" the enum cycles through it first; where
	// it does not, the form must not offer a value that would be refused.
	if c := by["effort"].Choices; len(c) == 0 || c[0] != "" || c[len(c)-1] != "max" {
		t.Errorf("effort choices %q", c)
	}
	if c := by["decisions.endpoint"].Choices; len(c) == 0 || c[0] == "" {
		t.Errorf("decisions.endpoint offers an empty endpoint: %q", c)
	}
}

// Every name an enum lists is one its setter takes, and nothing the
// setter takes is dropped: the names are the setter's, not a second
// opinion.
func TestEnumChoicesAreAcceptedByTheirSetters(t *testing.T) {
	for _, s := range Settings(nil) {
		if s.Kind != SettingEnum {
			continue
		}
		listed := map[string]bool{}
		for _, c := range s.Choices {
			listed[c] = true
			if err := ValidateSetting(nil, s.Key, c); err != nil {
				t.Errorf("%s offers %q, which is refused: %v", s.Key, c, err)
			}
		}
		for _, c := range enumChoices(nil, s.Key) {
			if !listed[c] {
				t.Errorf("%s: %q is accepted but not offered", s.Key, c)
			}
		}
	}
}

func TestValidateSettingDoesNotTouchTheConfig(t *testing.T) {
	cfg := &Config{Model: "keep", Spend: &SpendConfig{DailyUSD: 3}}
	if err := ValidateSetting(cfg, "model", "other"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSetting(cfg, "spend.daily_usd", "9"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSetting(cfg, "decisions.triage", "true"); err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "keep" || cfg.Spend.DailyUSD != 3 || cfg.Decisions != nil {
		t.Fatalf("validation changed the config: %+v", cfg)
	}
	if ValidateSetting(cfg, "max_tokens", "-4") == nil || ValidateSetting(cfg, "nope", "1") == nil {
		t.Fatal("junk was accepted")
	}
}

// SettingValue reads back what a setter stored, for every key: the form's
// "current value" cannot drift from what /config writes.
func TestSettingValueReadsBackEverySetterKey(t *testing.T) {
	candidates := []string{"7", "x", "30s", "https://x.test/v1", "X_KEY", "jev-1.2.3"}
	for _, s := range Settings(nil) {
		cfg := &Config{}
		// Unset reads as empty, or as the zero of a field the file always
		// writes (a plain bool or int is never absent).
		if got := SettingValue(cfg, s.Key); got != "" && got != "false" && got != "0" {
			t.Errorf("%s: unset reads %q", s.Key, got)
		}
		tries := candidates
		switch s.Kind {
		case SettingBool:
			tries = []string{"true"}
		case SettingEnum:
			for _, c := range s.Choices {
				if c != "" {
					tries = []string{c}
				}
			}
		}
		done := false
		for _, v := range tries {
			applied, err := ApplyKV(cfg, s.Key, v)
			if err != nil {
				continue
			}
			done = true
			if got, want := SettingValue(cfg, s.Key), fmt.Sprint(applied); got != want {
				t.Errorf("%s: set %q, stored %q, read back %q", s.Key, v, want, got)
			}
			break
		}
		if !done {
			t.Errorf("%s: none of %q was accepted, so its read-back is untested", s.Key, tries)
		}
	}
}
