package main

import (
	"testing"

	"github.com/xmonader/janetcode/internal/lsp"
)

// rename_symbol is deferred, and there only with a language server
// configured and JANETCODE_OFF=rename unset.
func TestRenameSymbolRegistration(t *testing.T) {
	for name, c := range map[string]struct {
		off      string
		disabled bool
		want     bool
	}{
		"default":      {want: true},
		"switched off": {off: "rename"},
		"no lsp":       {disabled: true},
	} {
		t.Setenv("JANETCODE_OFF", c.off)
		d, sess := buildTestDeps(t)
		d.cfg.LSP = lsp.Config{Disabled: c.disabled}
		b, err := buildAgent(d, sess, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(b.close)
		deferred := false
		for _, def := range b.agent.Tools.Deferred() {
			deferred = deferred || def.Name == "rename_symbol"
		}
		_, registered := b.agent.Tools.Get("rename_symbol")
		if deferred != c.want || registered != c.want {
			t.Errorf("%s: registered %v, deferred %v, want %v", name, registered, deferred, c.want)
		}
	}
}
