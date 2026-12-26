package team

import (
	"slices"
	"strings"
)

// Validate says what is wrong with the team's members and flow. It also
// gives every name the spelling of its declaration.
func (s *Spec) Validate() error {
	if len(s.Members) == 0 {
		return s.errorf(nil, "", "a team needs at least one member: a \"## name\" heading with what it does")
	}
	if len(s.Members) > MaxMembers {
		return s.errorf(&s.Members[MaxMembers], "", "a team has at most %d members", MaxMembers)
	}
	seen := map[string]bool{}
	for i := range s.Members {
		m := &s.Members[i]
		if !ValidName(m.Name) {
			return s.errorf(m, "", "a name is letters, digits, - and _ (and not task-<n>), not %q", m.Name)
		}
		if seen[strings.ToLower(m.Name)] {
			return s.errorf(m, "", "two members are called %q", m.Name)
		}
		seen[strings.ToLower(m.Name)] = true
		if m.Body == "" && m.Role == "" && m.Agent == "" {
			return s.errorf(m, "", "say what it does")
		}
		for key, v := range map[string]string{"model": m.Model, "persona": m.Persona, "role": m.Role, "agent": m.Agent} {
			if strings.ContainsAny(v, "\n\r") {
				return s.errorf(m, key, "must be one line")
			}
		}
		if m.MaxTurns < 0 || m.MaxTurns > maxTurns {
			return s.errorf(m, "max_turns", "want 1 to %d", maxTurns)
		}
	}
	if strings.ContainsAny(s.Description, "\n\r") {
		return s.errorf(nil, "description", "must be one line")
	}
	if s.Coordinator != "" {
		m, ok := s.Member(s.Coordinator)
		if !ok {
			return s.errorf(nil, "coordinator", "no member is called %q", s.Coordinator)
		}
		s.Coordinator = m.Name
		if len(s.Members) == 1 {
			return s.errorf(nil, "coordinator", "a coordinator needs somebody to coordinate")
		}
	}
	for i := range s.Members {
		m := &s.Members[i]
		for key, names := range map[string][]string{"sends_back_to": m.SendsBack, "can_ask": m.CanAsk} {
			for j, n := range names {
				other, ok := s.Member(n)
				if !ok {
					return s.errorf(m, key, "no member is called %q", n)
				}
				if other.Name == m.Name {
					return s.errorf(m, key, "it cannot name itself")
				}
				names[j] = other.Name
			}
		}
	}
	return s.validateFlow()
}

func (s *Spec) validateFlow() error {
	used := map[string]bool{}
	for _, stage := range s.Stages {
		in := map[string]bool{}
		var editors []string
		for _, n := range stage {
			m, ok := s.Member(n)
			if !ok {
				return s.errorf(nil, "flow", "no member is called %q", n)
			}
			if in[m.Name] {
				return s.errorf(nil, "flow", "%s is twice in one step", m.Name)
			}
			in[m.Name], used[m.Name] = true, true
			if m.Edit {
				editors = append(editors, m.Name)
			}
		}
		if len(editors) > 1 {
			return s.errorf(nil, "flow", "%s both edit in the same step; only one may, so put them in separate steps", strings.Join(editors, " and "))
		}
		if len(editors) == 1 && len(stage) > 1 {
			return s.errorf(nil, "flow", "%s edits while others work in the same step and would read a moving tree; give it a step of its own", editors[0])
		}
	}
	// With a coordinator the flow is only its suggestion.
	if s.Coordinator != "" {
		return nil
	}
	for i := range s.Members {
		m := &s.Members[i]
		mine := s.stagesOf(m.Name)
		if !used[m.Name] {
			return s.errorf(m, "", "it is not in the flow, so it would never work; add it to the flow, or if it coordinates the others set coordinator to its name and leave flow out")
		}
		for _, t := range m.SendsBack {
			theirs := s.stagesOf(t)
			if len(theirs) == 0 || theirs[0] >= slices.Max(mine) {
				return s.errorf(m, "sends_back_to", "%s must work in an earlier step than %s (flow: %s); only the member that reviews or tests needs sends_back_to, naming whose work it checks", t, m.Name, s.Flow())
			}
		}
	}
	return nil
}
