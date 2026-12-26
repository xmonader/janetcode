package skill

import (
	"fmt"
	"slices"
	"strings"
)

// A skill can be turned off without touching its file: it leaves the
// prompt index, is not attached on its own and the skill tool does not
// find it. Typing /<name> still runs it, since that is the user asking.
//
// The set lives on the Injector because everything that reads skills for
// the model already goes through it. Turning one off never rebuilds the
// prompt index, which would cost the cached prefix: the line goes when
// the index is next rebuilt anyway (/reload, compaction).

// SetDisabled replaces the set of skills that are off.
func (in *Injector) SetDisabled(names []string) {
	if in == nil {
		return
	}
	in.offMu.Lock()
	defer in.offMu.Unlock()
	in.off = map[string]bool{}
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			in.off[strings.ToLower(n)] = true
		}
	}
}

// Disabled is the set of skills that are off, sorted.
func (in *Injector) Disabled() []string {
	if in == nil {
		return nil
	}
	in.offMu.Lock()
	defer in.offMu.Unlock()
	out := make([]string, 0, len(in.off))
	for n := range in.off {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Filter marks the skills that are off, in place, and returns them.
func (in *Injector) Filter(skills []Skill) []Skill {
	if in == nil {
		return skills
	}
	in.offMu.Lock()
	defer in.offMu.Unlock()
	for i := range skills {
		if in.off[strings.ToLower(skills[i].Name)] {
			skills[i].Off, skills[i].ModelInvocable = true, false
		}
	}
	return skills
}

const switchUsage = "usage: /skills [off <name> | on <name>]"

// Switch is "/skills off <name>" and "/skills on <name>". skills are the
// installed ones; save writes the new list to the config file. It returns
// what to tell the user.
func (in *Injector) Switch(skills []Skill, arg string, save func(disabled []string) error) (string, error) {
	verb, name, _ := strings.Cut(strings.TrimSpace(arg), " ")
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	if (verb != "off" && verb != "on") || name == "" {
		return "", fmt.Errorf("%s", switchUsage)
	}
	if in == nil {
		return "", fmt.Errorf("this session has no skills to switch")
	}
	key := strings.ToLower(name)
	installed := slices.ContainsFunc(skills, func(s Skill) bool { return strings.EqualFold(s.Name, name) })
	list := in.Disabled()
	// A name left in the list by a skill since removed can still be
	// turned back on.
	if !installed && !(verb == "on" && slices.Contains(list, key)) {
		return "", fmt.Errorf("no skill named %q; /skills lists them", name)
	}
	list = slices.DeleteFunc(list, func(n string) bool { return n == key })
	msg := name + " is on: attached automatically again, and back in the prompt's skill list at the next /reload or compaction"
	if verb == "off" {
		list = append(list, key)
		msg = name + " is off: not attached from now on; its line leaves the prompt's skill list at the next /reload or compaction (not now, which would re-send the prompt uncached). /" + name + " still runs it"
	}
	in.SetDisabled(list)
	if save != nil {
		if err := save(in.Disabled()); err != nil {
			return "", fmt.Errorf("%s for this session only, not saved: %w", name+" switched "+verb, err)
		}
	}
	return msg, nil
}
