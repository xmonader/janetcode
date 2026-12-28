package settingsapply

import (
	"slices"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/config"
)

// RemoveProvider removes a saved provider (see config.RemoveProvider) and
// turns off in the running agent what was cleared with it. inUse is the
// provider the session is on. It returns what else was cleared.
func RemoveProvider(cfg *config.Config, a *agent.Agent, path, name, inUse string) ([]string, error) {
	if err := cfg.RemoveRefusal(name, inUse); err != nil {
		return nil, err
	}
	cleared, err := cfg.RemoveProvider(path, name, a.Settings().Model)
	if err != nil {
		return nil, err
	}
	// Only what was cleared: a flag or the environment may have set the
	// others for this run.
	for _, key := range cleared {
		switch key {
		case "route_cheap":
			a.SetRouteCheap("")
		case "strong_model":
			a.SetStrongModel("")
		case "advisor_model":
			a.SetAdvisorModel("")
		case "vision_model":
			a.SetVisionModel("")
		case "approver_model":
			a.SetApproverModel("")
		case "fallback_models":
			a.Fallbacks = slices.Clone(cfg.FallbackModels)
		}
	}
	return cleared, nil
}

// RemovedNote says what RemoveProvider did, in plain words.
func RemovedNote(name string, cleared []string) string {
	words := map[string]string{
		"route_cheap": "the cheap model", "strong_model": "the strong model", "advisor_model": "the advisor model",
		"vision_model": "the vision model", "approver_model": "the approver model",
		"fallback_models": "fallback models", "favorite_models": "favorites", "routes": "routes",
	}
	note := "removed " + name
	for i, key := range cleared {
		sep := ", "
		if i == 0 {
			sep = " · also cleared "
		}
		note += sep + words[key]
	}
	return note
}
