package webui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/settingsapply"
	"github.com/xmonader/janetcode/internal/textfmt"
)

func (s *server) model(arg string) {
	ag := s.opts.Agent
	if arg == "" {
		s.notice("model: " + ag.Settings().Model + " (" + s.provider() + ") · /model <name> switches, across providers when the name routes elsewhere")
		return
	}
	cfg := s.opts.Config
	var prov llm.Provider
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	name, modelID, explicit, err := cfg.ModelChoice(arg)
	if err != nil {
		s.errf("%v", err)
		return
	}
	if err := settingsapply.Allowed(cfg, "", "", modelID); err != nil {
		s.errf("%v", err)
		return
	}
	if cfg != nil && explicit && name != cfg.Provider {
		if err := settingsapply.Allowed(cfg, name, cfg.Providers[name].Type, modelID); err != nil {
			s.errf("%v", err)
			return
		}
		if s.opts.BuildProvider == nil {
			s.errf("provider switching is not available in this build")
			return
		}
		prov, err = s.opts.BuildProvider(name)
		if err != nil {
			s.errf("%v", err)
			return
		}
		cfg.Provider = name
		s.setProvider(name)
	} else if cfg != nil && !explicit && s.opts.Models != nil {
		// The name may belong to a provider other than the one in use;
		// follow it rather than sending it to the wrong endpoint.
		if name, ok := cfg.RouteFor(modelID); ok && name != cfg.Provider {
			if err := settingsapply.Allowed(cfg, name, cfg.Providers[name].Type, ""); err != nil {
				s.errf("%v", err)
				return
			}
			p, _, err := s.opts.Models(modelID)
			if err != nil {
				s.errf("%v", err)
				return
			}
			prov = p
			cfg.Provider = name
			s.setProvider(name)
			s.notice("switched to provider " + name + " for " + modelID)
		}
	}
	settingsapply.SwitchModel(cfg, ag, modelID, prov)
	if cfg != nil {
		cfg.Model = modelID
		if s.opts.ConfigPath != "" {
			if err := config.Update(s.opts.ConfigPath, cfg.Provider, cfg.Active(), modelID); err != nil {
				s.errf("saving config: %v", err)
			}
		}
	}
	s.notice("model set to " + modelID + " on " + s.provider())
	s.emit(envelope{Type: "hello", Hello: ptr(s.hello())})
}

// fork branches the conversation: the fork continues here, the original
// stays untouched on disk.
func (s *server) fork(arg string) error {
	if s.sess() == nil {
		return fmt.Errorf("no session to fork")
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if running {
		return fmt.Errorf("wait for the current turn to finish before forking")
	}
	stay, title := session.StayArg(arg)
	ns, err := session.Fork(filepath.Dir(s.sess().Path()), s.sess(), title)
	if err != nil {
		return err
	}
	if stay {
		s.notice(fmt.Sprintf("forked → %s · this session stays here, resume the copy to take the other path", ns.Meta.ID))
		return nil
	}
	old := s.sess().Label()
	s.setSession(ns)
	s.opts.CD.SetSession(ns)
	if err := s.opts.Agent.ForkSession(ns); err != nil {
		s.errf("fork: %v", err)
	}
	s.notice(fmt.Sprintf("forked %s → %s · this session continues from the fork, the original is unchanged", old, ns.Meta.ID))
	s.emit(envelope{Type: "hello", Hello: ptr(s.hello())})
	return nil
}

func (s *server) configKV(arg string) {
	if strings.TrimSpace(arg) == "" {
		s.notice("usage: /config key=value")
		return
	}
	key, val, ok := strings.Cut(arg, "=")
	if !ok {
		s.errf("usage: /config key=value")
		return
	}
	s.cfgMu.Lock()
	applied, err := settingsapply.Apply(s.opts.Config, s.opts.Agent, s.opts.ConfigPath, key, val)
	s.cfgMu.Unlock()
	if err != nil {
		s.errf("config: %v", err)
		return
	}
	if gone, ok := applied.(config.Gone); ok {
		s.notice(string(gone))
		return
	}
	s.notice("config " + strings.TrimSpace(key) + "=" + fmt.Sprint(applied))
}

func (s *server) pin(arg string) {
	ag := s.opts.Agent
	if arg == "" {
		pins := ag.PinsSnapshot()
		if len(pins) == 0 {
			s.notice("no pins: /pin <note> or /pin @path")
			return
		}
		var sb strings.Builder
		for i, p := range pins {
			fmt.Fprintf(&sb, "%d. %s\n", i+1, textfmt.Clip(strings.ReplaceAll(p, "\n", " "), 120))
		}
		s.sheet("pins", sb.String())
		return
	}
	text, err := agent.PinText(s.cwd(), arg)
	if err != nil {
		s.errf("pin: %v", err)
		return
	}
	arg = text
	s.notice(fmt.Sprintf("pinned (%d)", ag.Pin(arg)))
}

func (s *server) export(path string) {
	if path == "" && s.sess() != nil {
		path = "janetcode-" + s.sess().Meta.ID + ".md"
	}
	if path == "" {
		s.errf("usage: /export [file.md]")
		return
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.cwd(), path)
	}
	var sb strings.Builder
	for _, e := range s.snapshotEntries() {
		switch e.Kind {
		case "user":
			fmt.Fprintf(&sb, "## user\n\n%s\n\n", e.Text)
		case "assistant":
			fmt.Fprintf(&sb, "## assistant\n\n%s\n\n", e.Text)
		case "tool":
			fmt.Fprintf(&sb, "### %s %s\n\n```\n%s\n```\n\n", e.Name, e.Summary, e.Output)
		}
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		s.errf("export: %v", err)
		return
	}
	s.notice("wrote " + path)
}

// snapshotEntries copies the thread out. Copies, not the pointers: the
// entries belong to s.mu and a turn may still be writing to them.
func (s *server) snapshotEntries() []entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]entry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, *e)
	}
	return out
}
