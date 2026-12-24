package openai

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
)

// DeepSeek, Zhipu (GLM) and Moonshot (Kimi) each take reasoning controls
// of their own on their own hosts: a "thinking" object to turn it off,
// and on some models a flat reasoning_effort with a shorter ladder than
// llm.EffortTiers. Nothing here is sent to any other host, and nothing at
// all unless a tier is asked for or thinking is turned off.

type vendor int

const (
	vendorNone vendor = iota
	vendorDeepSeek
	vendorGLM
	vendorKimi
)

// vendorOf names the vendor whose own API base points at.
func vendorOf(base string) vendor {
	u, err := url.Parse(base)
	if err != nil {
		return vendorNone
	}
	h := strings.ToLower(u.Hostname())
	under := func(d string) bool { return h == d || strings.HasSuffix(h, "."+d) }
	switch {
	case under("api.deepseek.com"):
		return vendorDeepSeek
	case under("z.ai") || under("bigmodel.cn"):
		return vendorGLM
	case h == "api.kimi.com" || h == "api.kimi.ai" || h == "api.moonshot.ai" || h == "api.moonshot.cn":
		return vendorKimi
	}
	return vendorNone
}

// modelReasoning is what one model on a vendor's host accepts.
type modelReasoning struct {
	// tiers is the reasoning_effort value sent for each of
	// llm.EffortTiers, nil when the model has no tiers.
	tiers []string
	// canDisable: it takes thinking {type: disabled}.
	canDisable bool
	// offEffort is the lightest tier, for a model that cannot be turned
	// off.
	offEffort string
}

var (
	// lowHighMax is the ladder DeepSeek and Kimi document.
	lowHighMax = []string{"low", "high", "high", "high", "max"}
	// highMax is GLM 5.2, whose lightest depth is high.
	highMax = []string{"high", "high", "high", "max", "max"}
	// glmGraded is GLM 5.3 and newer.
	glmGraded = []string{"low", "medium", "high", "max", "max"}

	glmVersion = regexp.MustCompile(`^glm-(\d+)(?:\.(\d+))?`)
)

func reasoningOf(v vendor, model string) modelReasoning {
	m := strings.ToLower(strings.TrimSpace(model))
	switch v {
	case vendorDeepSeek:
		return modelReasoning{tiers: lowHighMax, canDisable: true}
	case vendorKimi:
		r := modelReasoning{canDisable: true}
		// The models whose /models entry lists think_efforts.
		if m == "kimi-for-coding" || m == "k3" || strings.HasPrefix(m, "k3-") ||
			strings.HasPrefix(m, "k3.") || strings.HasPrefix(m, "kimi-k3") {
			r.tiers = lowHighMax
		}
		return r
	case vendorGLM:
		g := glmVersion.FindStringSubmatch(m)
		if g == nil {
			break
		}
		major, _ := strconv.Atoi(g[1])
		minor, _ := strconv.Atoi(g[2])
		switch ver := major*100 + minor; {
		case ver < 405:
		case ver < 502:
			return modelReasoning{canDisable: true}
		case ver == 502:
			return modelReasoning{tiers: highMax, canDisable: true}
		case ver == 503:
			// 5.3 refuses thinking disabled with a 400.
			return modelReasoning{tiers: glmGraded, offEffort: "low"}
		default:
			return modelReasoning{tiers: glmGraded, canDisable: true}
		}
	}
	return modelReasoning{}
}

// setReasoning adds the vendor's reasoning fields to w: off when off is
// set and the model has a way, else the tier when it has tiers.
func setReasoning(w *wireRequest, v vendor, effort string, off bool) {
	r := reasoningOf(v, w.Model)
	if off {
		if r.canDisable {
			w.Thinking = &wireThinking{Type: "disabled"}
			return
		}
		if r.offEffort != "" {
			w.ReasoningEffort = r.offEffort
			return
		}
	}
	if rank := llm.EffortRank(effort); rank >= 0 && r.tiers != nil {
		w.ReasoningEffort = r.tiers[rank]
	}
}

// tierNote says how a ladder shorter than llm.EffortTiers is spelled.
func tierNote(model string, tiers []string) string {
	var have, moved []string
	for i, t := range llm.EffortTiers {
		if tiers[i] == t {
			have = append(have, t)
		} else {
			moved = append(moved, t+" as "+tiers[i])
		}
	}
	if len(moved) == 0 {
		return ""
	}
	return model + " has " + strings.Join(have, ", ") + "; sends " + strings.Join(moved, ", ")
}

// EffortSupport implements llm.ModelEffortAware: on the vendors' own
// hosts the answer depends on the model.
func (p *Provider) EffortSupport(model string) (bool, string) {
	v := vendorOf(p.cfg.BaseURL)
	if v == vendorNone {
		return openRouterHost(p.cfg.BaseURL), ""
	}
	r := reasoningOf(v, model)
	switch {
	case p.fieldsRefused(model):
		return false, "the server refused the reasoning fields for " + model
	case p.cfg.DisableThinking && r.canDisable:
		return false, `thinking is off ("thinking": false), so no tier is sent`
	case p.cfg.DisableThinking && r.offEffort != "":
		return false, model + ` cannot turn thinking off; with "thinking": false every call asks for ` + r.offEffort
	case r.tiers != nil:
		return true, tierNote(model, r.tiers)
	case r.canDisable:
		return false, model + ` has thinking on or off only, no tiers ("thinking": false turns it off)`
	}
	return false, ""
}
