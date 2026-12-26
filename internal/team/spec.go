// Package team is the engine of agent teams: the description of a team (a
// markdown file or the team tool's JSON, read into the same Spec), its
// validation, and the scheduler that moves work between members. Code, not
// a model, decides who runs next, except for the assignments of a
// coordinator the team's author chose. It knows nothing of agents: members
// run through the Runner interface.
package team

import (
	"fmt"
	"slices"
	"strings"
)

// The bounds every team has, whatever its file says.
const (
	MaxMembers = 8
	// MaxAsks is how many questions one member may ask in one of its turns.
	MaxAsks = 5
	// DefaultRounds is how many times a flow may jump back.
	DefaultRounds = 3
	// DefaultCoordinatorRounds is how many turns a coordinator has after
	// its first.
	DefaultCoordinatorRounds = 8
	maxRounds                = 30
	maxTurns                 = 200
	maxFileBytes             = 64 << 10
)

// Member is one agent of a team, as its author described it.
type Member struct {
	Name string
	// Role is a file's "role": the name of an agent profile when there is
	// one of that name, and otherwise words for the prompt. Agent is the
	// tool's "agent", which must name a profile.
	Role  string
	Agent string

	Model     string
	Persona   string
	Edit      bool
	Tools     []string
	MaxTurns  int
	SendsBack []string
	CanAsk    []string
	Body      string

	// lines is where each setting stood in the file, "" for the heading.
	lines map[string]int
}

// Spec is a team.
type Spec struct {
	Name        string
	Description string
	Notes       string
	// Stages is the flow: the members of a stage work at the same time.
	Stages [][]string
	// FlowGiven says the author wrote the flow; otherwise it is the
	// members in file order.
	FlowGiven   bool
	Coordinator string
	MaxRounds   int
	MaxCost     float64
	MaxMinutes  int
	Members     []Member

	lines map[string]int
}

// Member finds a member by name, ignoring case.
func (s *Spec) Member(name string) (*Member, bool) {
	name = strings.TrimSpace(name)
	for i := range s.Members {
		if strings.EqualFold(s.Members[i].Name, name) {
			return &s.Members[i], true
		}
	}
	return nil, false
}

// Editors are the names of the members that may edit.
func (s *Spec) Editors() []string {
	var out []string
	for _, m := range s.Members {
		if m.Edit {
			out = append(out, m.Name)
		}
	}
	return out
}

// Rounds is the limit on jumps back, or on a coordinator's further turns.
func (s *Spec) Rounds() int {
	switch {
	case s.MaxRounds > 0:
		return s.MaxRounds
	case s.Coordinator != "":
		return DefaultCoordinatorRounds
	}
	return DefaultRounds
}

// Flow is the flow as one writes it: "ada -> rex & uma -> ada".
func (s *Spec) Flow() string {
	parts := make([]string, len(s.Stages))
	for i, st := range s.Stages {
		parts[i] = strings.Join(st, " & ")
	}
	return strings.Join(parts, " -> ")
}

// stagesOf are the indexes of the stages name is in.
func (s *Spec) stagesOf(name string) []int {
	var out []int
	for i, st := range s.Stages {
		if slices.ContainsFunc(st, func(n string) bool { return strings.EqualFold(n, name) }) {
			out = append(out, i)
		}
	}
	return out
}

// Error is something wrong with a team that its author can act on: where
// (the line of a file, the member), the setting and what to do.
type Error struct {
	Line   int
	Member string
	Key    string
	Msg    string
}

func (e *Error) Error() string {
	var at []string
	if e.Line > 0 {
		at = append(at, fmt.Sprintf("line %d", e.Line))
	}
	if e.Member != "" {
		at = append(at, "member "+e.Member)
	}
	if e.Key != "" {
		at = append(at, e.Key)
	}
	if len(at) == 0 {
		return e.Msg
	}
	return strings.Join(at, ", ") + ": " + e.Msg
}

func (s *Spec) errorf(m *Member, key, format string, args ...any) error {
	e := &Error{Key: key, Msg: fmt.Sprintf(format, args...)}
	switch {
	case m != nil:
		e.Member = m.Name
		if e.Line = m.lines[key]; e.Line == 0 {
			e.Line = m.lines[""]
		}
	default:
		e.Line = s.lines[key]
	}
	return e
}

// MemberError is an error about one member's setting, saying where it was
// written, for a check the parser cannot make itself.
func (s *Spec) MemberError(name, key, format string, args ...any) error {
	m, _ := s.Member(name)
	return s.errorf(m, key, format, args...)
}

// Summary is what a member does, in a line.
func Summary(m Member) string {
	line, _, _ := strings.Cut(strings.TrimSpace(m.Body), "\n")
	if line == "" {
		line = m.Role
	}
	if line == "" {
		line = m.Agent
	}
	if r := []rune(line); len(r) > 160 {
		line = string(r[:160]) + "…"
	}
	return line
}
