package team

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Render writes the team as a file Parse reads back to the same team. It
// fails when it cannot, rather than write a file that means something else.
func (s Spec) Render() (string, error) {
	var b strings.Builder
	b.WriteString("---\n")
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	quoted := func(v string) string {
		if unquote(v) != v {
			return `"` + v + `"`
		}
		return v
	}
	line("description", quoted(s.Description))
	if s.FlowGiven {
		line("flow", s.Flow())
	}
	line("coordinator", s.Coordinator)
	if s.MaxRounds > 0 {
		line("max_rounds", strconv.Itoa(s.MaxRounds))
	}
	if s.MaxCost > 0 {
		line("max_cost", strconv.FormatFloat(s.MaxCost, 'f', -1, 64))
	}
	if s.MaxMinutes > 0 {
		line("max_minutes", strconv.Itoa(s.MaxMinutes))
	}
	b.WriteString("---\n")
	if s.Notes != "" {
		b.WriteString(noHeadings(s.Notes) + "\n")
	}
	for _, m := range s.Members {
		fmt.Fprintf(&b, "\n## %s\n", m.Name)
		role := m.Role
		if role == "" {
			role = m.Agent
		}
		line("role", quoted(role))
		line("model", quoted(m.Model))
		line("persona", quoted(m.Persona))
		// Always written, so that the settings block is never empty and
		// the description cannot be read as one.
		if m.Edit {
			line("edit", "yes")
		} else {
			line("edit", "no")
		}
		line("tools", strings.Join(m.Tools, ", "))
		if m.MaxTurns > 0 {
			line("max_turns", strconv.Itoa(m.MaxTurns))
		}
		line("sends back to", strings.Join(m.SendsBack, ", "))
		line("can ask", strings.Join(m.CanAsk, ", "))
		if m.Body != "" {
			b.WriteString("\n" + noHeadings(m.Body) + "\n")
		}
	}
	out := b.String()
	back, err := Parse(s.Name, out)
	if err != nil {
		return "", fmt.Errorf("this team cannot be written as a file: %w", err)
	}
	if !reflect.DeepEqual(plain(back), plain(s)) {
		return "", fmt.Errorf("this team cannot be written as a file: it would not read back the same")
	}
	return out, nil
}

// noHeadings keeps a description's own "## " lines from starting a member.
func noHeadings(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "## ") {
			lines[i] = "#" + l
		}
	}
	return strings.Join(lines, "\n")
}

// plain is a Spec as it compares across a round trip: without line numbers,
// with a tool's agent read as a role and descriptions as Render keeps them.
func plain(s Spec) Spec {
	s.lines = nil
	s.Notes = noHeadings(strings.TrimSpace(s.Notes))
	ms := make([]Member, len(s.Members))
	for i, m := range s.Members {
		m.lines = nil
		if m.Role == "" {
			m.Role = m.Agent
		}
		m.Agent = ""
		m.Body = noHeadings(strings.TrimSpace(m.Body))
		if len(m.Tools) == 0 {
			m.Tools = nil
		}
		if len(m.SendsBack) == 0 {
			m.SendsBack = nil
		}
		if len(m.CanAsk) == 0 {
			m.CanAsk = nil
		}
		ms[i] = m
	}
	s.Members = ms
	return s
}
