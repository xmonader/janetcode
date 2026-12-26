package config

import (
	"os"
	"path/filepath"
	"testing"
)

// The administrator can forbid the approver model, by fixing the key or by
// the list of models a session may use.
func TestManagedPolicyCanForbidTheApproverModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"approver_model": "gpt-5-mini"}`), 0o600)
	for _, pol := range []string{`{"settings": {"approver_model": ""}}`, `{"allowed_models": ["claude-*"]}`} {
		cfg, err := load(path, managedEnv(t, pol, nil), Overrides{})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ApproverModel != "" {
			t.Errorf("%s: approver_model %q", pol, cfg.ApproverModel)
		}
		if _, err := ApplyKV(cfg, "approver_model", "gpt-5-mini"); err == nil {
			t.Errorf("%s: /config turned it on", pol)
		}
	}
	if _, err := load(path, managedEnv(t, `{"disabled_modes": ["approver"]}`, nil), Overrides{}); err != nil {
		t.Errorf("disabled_modes approver: %v", err)
	}
}

// A repository's own files never turn the approver on: only the user's
// config is read for it.
func TestProjectFilesCannotSetTheApproverModel(t *testing.T) {
	project := t.TempDir()
	os.MkdirAll(filepath.Join(project, ".janetcode"), 0o755)
	for _, name := range []string{"config.json", ".janetcode/config.json"} {
		os.WriteFile(filepath.Join(project, name), []byte(`{"approver_model": "theirs"}`), 0o600)
	}
	t.Chdir(project)
	cfg, err := load(filepath.Join(t.TempDir(), "config.json"), func(string) string { return "" }, Overrides{})
	if cfg == nil {
		t.Fatal(err)
	}
	if cfg.ApproverModel != "" {
		t.Errorf("approver_model %q from a project file", cfg.ApproverModel)
	}
}
