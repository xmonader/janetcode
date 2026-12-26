package config

import "testing"

func TestKeepAwakeDefaultsTrueAndSets(t *testing.T) {
	var nilCfg *Config
	if !nilCfg.KeepAwakeEnabled() {
		t.Fatal("nil config KeepAwakeEnabled is false, want default true")
	}
	c := &Config{}
	if !c.KeepAwakeEnabled() {
		t.Fatal("unset keep_awake should default to true")
	}
	if _, err := ApplyKV(c, "keep_awake", "false"); err != nil {
		t.Fatal(err)
	}
	if c.KeepAwakeEnabled() {
		t.Fatal("keep_awake=false did not take effect")
	}
	if _, err := ApplyKV(c, "keep_awake", "true"); err != nil {
		t.Fatal(err)
	}
	if !c.KeepAwakeEnabled() {
		t.Fatal("keep_awake=true did not take effect")
	}
	if _, err := ApplyKV(c, "keep_awake", "sometimes"); err == nil {
		t.Fatal("invalid boolean was accepted")
	}
	if s := SettingValue(c, "keep_awake"); s != "true" {
		t.Fatalf("SettingValue = %q, want true", s)
	}
}
