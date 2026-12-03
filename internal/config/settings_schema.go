package config

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/shell"
)

// What a form needs to know about a setting that the setters table does
// not say: whether it is a switch, one of a few names, a number or free
// text, what the current value is, and whether a typed value would be
// accepted. The kind is read off the setter itself by feeding it values
// (a switch takes true and false, a number takes 1 and not x), so a new
// key in the table shows up in a settings form with the right control
// and no second list to keep in step; only the names an enum may take
// have to be said, below.

// SettingKind is how a setting is edited.
type SettingKind int

const (
	SettingText   SettingKind = iota // any text the setter accepts
	SettingBool                      // true or false
	SettingEnum                      // one of Choices
	SettingNumber                    // an integer or an amount
)

// Setting is one settable key with the way to edit it.
type Setting struct {
	Key  string
	Kind SettingKind
	// Choices are the values an enum takes, in the order they cycle.
	// "" is among them when the setter accepts it, meaning "the default".
	Choices []string
}

// enumChoices names the values of the keys that take one of a few
// names. The setter is still the judge: Settings drops any name it
// refuses, and a test holds every name here to that.
func enumChoices(cfg *Config, key string) []string {
	switch key {
	case "effort":
		return llm.EffortTiers
	case "advisor_mode":
		return []string{"off", "always", "triggered"}
	case "advisor_turn_start_style":
		return []string{"plan", "orient"}
	case "sandbox":
		return append([]string{"off"}, shell.ProfileNames()...)
	case "decisions.endpoint":
		return DecisionEndpointNames()
	case "theme":
		out := []string{"auto", "dark", "light"}
		if cfg != nil && cfg.ThemeSet != nil {
			for _, n := range cfg.ThemeSet.Names() {
				if n != "auto" && n != "dark" && n != "light" {
					out = append(out, n)
				}
			}
		}
		return out
	}
	return nil
}

// Settings lists every key /config can set, in SettableKeys order, with
// the control each wants. cfg may be nil; it only adds the themes the
// loaded set knows.
func Settings(cfg *Config) []Setting {
	out := make([]Setting, 0, len(SettableKeys))
	for _, key := range SettableKeys {
		s := Setting{Key: key}
		accepts := func(v string) bool { return ValidateSetting(nil, key, v) == nil }
		switch choices := enumChoices(cfg, key); {
		case choices != nil:
			s.Kind = SettingEnum
			if accepts("") {
				s.Choices = append(s.Choices, "")
			}
			for _, c := range choices {
				if ValidateSetting(cfg, key, c) == nil {
					s.Choices = append(s.Choices, c)
				}
			}
		case accepts("true") && accepts("false") && !accepts("x"):
			s.Kind = SettingBool
		case accepts("1") && !accepts("x"):
			s.Kind = SettingNumber
		}
		out = append(out, s)
	}
	return out
}

// ValidateSetting reports whether /config key=val would be accepted,
// without changing cfg: the setter runs on a copy whose nested blocks
// are dropped, so a block-writing key cannot reach the real one. cfg may
// be nil, which skips the checks that need a loaded config (themes, the
// managed policy).
func ValidateSetting(cfg *Config, key, val string) error {
	var scratch Config
	if cfg != nil {
		scratch = *cfg
		scratch.Decisions, scratch.Voice, scratch.Spend = nil, nil, nil
	}
	_, err := ApplyKV(&scratch, key, val)
	return err
}

// SettingValue is the current value of a key, spelled as /config would
// take it back, or "" when the key is unset and the default applies. It
// reads the config's own JSON form, whose keys are the setter keys, so
// no per-key getter is needed.
func SettingValue(cfg *Config, key string) string {
	if cfg == nil {
		return ""
	}
	if key == "decisions.endpoint" {
		if cfg.Decisions == nil {
			return ""
		}
		return cfg.Decisions.EndpointName()
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return ""
	}
	var node any
	if json.Unmarshal(b, &node) != nil {
		return ""
	}
	for _, part := range strings.Split(key, ".") {
		obj, ok := node.(map[string]any)
		if !ok {
			return ""
		}
		if node, ok = obj[part]; !ok {
			return ""
		}
	}
	switch v := node.(type) {
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}
