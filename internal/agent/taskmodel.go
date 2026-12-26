package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/persona"
	agentprofile "github.com/xmonader/janetcode/internal/skill/profile"
)

// ResolveModel finds the model named for a subagent, whoever named it: a
// task call, a profile, a persona or a team file. It returns the backend
// and the exact id, or an error; it never settles for another model. ""
// and "inherit" mean the session's own and give a nil provider and no id.
func (t *Task) ResolveModel(name string) (llm.Provider, string, error) {
	if name = strings.TrimSpace(name); name == "" || strings.EqualFold(name, "inherit") {
		return nil, "", nil
	}
	if t.Models == nil {
		return nil, "", errors.New("this session cannot route to another model; run the job without model, or switch the session with /model")
	}
	return t.Models(name)
}

// childModel is the model a new child was asked to run on: the call's,
// else its profile's, else its persona's. A file's name that cannot be
// found is an error naming the file.
func (t *Task) childModel(asked string, profile *agentprofile.Profile, pers *persona.Persona) (llm.Provider, string, error) {
	name, from := asked, ""
	switch {
	case name != "":
	case profile != nil && profile.Model != "":
		name, from = profile.Model, profile.Path
		if from == "" {
			from = "agent " + profile.Name
		}
	case pers != nil && pers.Model != "":
		name, from = pers.Model, pers.Path
		if from == "" {
			from = fmt.Sprintf("config \"personas\".%q", pers.Name)
		}
	}
	// A session with no routing takes a file's name as written, as it did.
	if from != "" && t.Models == nil {
		if strings.EqualFold(name, "inherit") {
			return nil, "", nil
		}
		return t.Parent.Settings().Provider, name, nil
	}
	prov, model, err := t.ResolveModel(name)
	if err != nil && from != "" {
		err = fmt.Errorf("%s: model: %w", from, err)
	}
	return prov, model, err
}

// ranOn says which model a child ran on when it is not the session's, so
// a report never leaves that to be assumed.
func (t *Task) ranOn(child *Agent) string {
	if m := child.Settings().Model; m != "" && m != t.Parent.Settings().Model {
		return " on " + m
	}
	return ""
}

const modelParam = "Optional: model for this job. Copy the user's words for it exactly; never guess an id. Cheaper for wide reading, stronger where it must be right."

// modelParamMax is the length the description had before aliases could be
// named in it; naming them may not grow it.
const modelParamMax = 181

// modelParamJSON describes the model parameter, naming as many of the
// user's aliases as fit.
func (t *Task) modelParamJSON() string {
	d := modelParam
	if t.Aliases != nil {
		list := ""
		for _, a := range t.Aliases() {
			next := list + ", " + a
			if list == "" {
				next = " Aliases, only if said: " + a
			}
			if len(d)+len(next)+1 > modelParamMax {
				break
			}
			list = next
		}
		if list != "" {
			d += list + "."
		}
	}
	b, err := json.Marshal(d)
	if err != nil {
		return `""`
	}
	return string(b)
}
