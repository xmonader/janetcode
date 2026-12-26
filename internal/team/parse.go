package team

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	// settingLine is a line under a member's heading read as a setting: up
	// to three words and a colon. Anything else starts the description.
	settingLine = regexp.MustCompile(`^([A-Za-z_]+(?: [A-Za-z_]+){0,2}):(?:[ \t]+(.*))?$`)
	nameRe      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	taskIDRe    = regexp.MustCompile(`(?i)^task-[0-9]+$`)
)

// ValidName reports whether s can name a team or a member.
func ValidName(s string) bool { return nameRe.MatchString(s) && !taskIDRe.MatchString(s) }

// keyOf folds the spellings of a setting: "sends back to", "sends_back_to".
func keyOf(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), " ", "_")
}

// Parse reads a team file and validates it. name is the file's name.
func Parse(name, text string) (Spec, error) {
	s := Spec{Name: name, lines: map[string]int{}}
	if !ValidName(name) {
		return s, &Error{Msg: fmt.Sprintf("a team's name is letters, digits, - and _, not %q", name)}
	}
	if len(text) > maxFileBytes {
		return s, &Error{Msg: fmt.Sprintf("the file is over %d KB", maxFileBytes>>10)}
	}
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	i := 0
	var flow string
	if len(lines) > 0 && lines[0] == "---" {
		closed := false
		for i = 1; i < len(lines); i++ {
			line := strings.TrimSpace(lines[i])
			if line == "---" {
				closed = true
				i++
				break
			}
			if strings.HasPrefix(lines[i], "## ") {
				break // a member's heading: the block was never closed
			}
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				return s, &Error{Line: i + 1, Msg: fmt.Sprintf("want key: value, got %q", line)}
			}
			key, v := keyOf(k), unquote(strings.TrimSpace(v))
			if _, twice := s.lines[key]; twice {
				return s, &Error{Line: i + 1, Key: key, Msg: "given twice"}
			}
			s.lines[key] = i + 1
			var err error
			switch key {
			case "description":
				s.Description = v
			case "flow":
				flow = v
			case "coordinator":
				s.Coordinator = v
			case "max_rounds":
				s.MaxRounds, err = positive(v, maxRounds)
			case "max_cost":
				s.MaxCost, err = money(v)
			case "max_minutes":
				s.MaxMinutes, err = positive(v, 24*60)
			default:
				return s, &Error{Line: i + 1, Key: strings.TrimSpace(k), Msg: "unknown setting; a team has description, flow, coordinator, max_rounds, max_cost and max_minutes"}
			}
			if err != nil {
				return s, &Error{Line: i + 1, Key: key, Msg: err.Error()}
			}
		}
		if !closed {
			return s, &Error{Line: 1, Msg: "the settings block has no closing ---"}
		}
	}

	var notes []string
	var m *Member
	var body []string
	settings, fenced := false, false
	end := func() {
		if m != nil {
			m.Body = strings.TrimSpace(strings.Join(body, "\n"))
			s.Members = append(s.Members, *m)
		}
		body = nil
	}
	for ; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if h, ok := strings.CutPrefix(line, "## "); ok && !fenced {
			end()
			m = &Member{Name: strings.TrimSpace(h), lines: map[string]int{"": i + 1}}
			settings = true
			continue
		}
		if m == nil {
			notes = append(notes, line)
			continue
		}
		if settings {
			t := strings.TrimRight(line, " \t")
			if t == "" {
				// Blank lines right under the heading are only layout.
				if len(m.lines) > 1 {
					settings = false
				}
				continue
			}
			if g := settingLine.FindStringSubmatch(t); g != nil {
				if err := s.setting(m, keyOf(g[1]), strings.TrimSpace(g[2]), i+1); err != nil {
					return s, err
				}
				continue
			}
			settings = false
		}
		body = append(body, line)
	}
	end()
	s.Notes = strings.TrimSpace(strings.Join(notes, "\n"))
	if err := s.setFlow(flow); err != nil {
		return s, err
	}
	return s, s.Validate()
}

func (s *Spec) setting(m *Member, key, v string, line int) error {
	v = unquote(v)
	if _, twice := m.lines[key]; twice {
		return &Error{Line: line, Member: m.Name, Key: key, Msg: "given twice"}
	}
	m.lines[key] = line
	var err error
	switch key {
	case "role":
		m.Role = v
	case "model":
		m.Model = v
	case "persona":
		m.Persona = v
	case "edit":
		m.Edit, err = yesNo(v)
	case "tools":
		m.Tools = list(v)
	case "max_turns":
		m.MaxTurns, err = positive(v, maxTurns)
	case "sends_back_to":
		m.SendsBack = list(v)
	case "can_ask":
		m.CanAsk = list(v)
	default:
		return &Error{Line: line, Member: m.Name, Key: key, Msg: "unknown setting; a member has role, model, persona, edit, tools, max_turns, sends back to and can ask (leave a blank line before a description that looks like a setting)"}
	}
	if err != nil {
		return &Error{Line: line, Member: m.Name, Key: key, Msg: err.Error()}
	}
	return nil
}

// setFlow reads "ada -> rex & uma -> ada"; empty is the members in order.
func (s *Spec) setFlow(flow string) error {
	s.Stages, s.FlowGiven = nil, strings.TrimSpace(flow) != ""
	if !s.FlowGiven {
		for _, m := range s.Members {
			s.Stages = append(s.Stages, []string{m.Name})
		}
		return nil
	}
	for _, stage := range strings.Split(strings.ReplaceAll(flow, "→", "->"), "->") {
		var names []string
		for _, n := range strings.Split(stage, "&") {
			n = strings.TrimSpace(n)
			if n == "" {
				return s.errorf(nil, "flow", "empty step in %q; write it as ada -> rex & uma -> ada", flow)
			}
			if m, ok := s.Member(n); ok {
				n = m.Name
			}
			names = append(names, n)
		}
		s.Stages = append(s.Stages, names)
	}
	return nil
}

// ToolMember is a member as the team tool's JSON gives it.
type ToolMember struct {
	Name      string   `json:"name"`
	Does      string   `json:"does"`
	Model     string   `json:"model,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	Persona   string   `json:"persona,omitempty"`
	Edit      bool     `json:"edit,omitempty"`
	SendsBack NameList `json:"sends_back_to,omitempty"`
	CanAsk    NameList `json:"can_ask,omitempty"`
}

// NameList is a list of names, which models also write as one string.
type NameList []string

func (n *NameList) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*n = list(one)
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("want a name or a list of names")
	}
	*n = many
	return nil
}

// Inline is a team described in a tool call.
type Inline struct {
	Members     []ToolMember
	Flow        string
	MaxRounds   int
	Coordinator string
}

// Build makes the Spec of a team described in a tool call, checked as a
// file is.
func (in Inline) Build(name string) (Spec, error) {
	s := Spec{Name: name, Coordinator: strings.TrimSpace(in.Coordinator), lines: map[string]int{}}
	if in.MaxRounds < 0 || in.MaxRounds > maxRounds {
		return s, &Error{Key: "max_rounds", Msg: fmt.Sprintf("want 1 to %d", maxRounds)}
	}
	s.MaxRounds = in.MaxRounds
	for _, t := range in.Members {
		s.Members = append(s.Members, Member{
			Name: strings.TrimSpace(t.Name), Body: strings.TrimSpace(t.Does), Model: strings.TrimSpace(t.Model),
			Agent: strings.TrimSpace(t.Agent), Persona: strings.TrimSpace(t.Persona), Edit: t.Edit,
			SendsBack: t.SendsBack, CanAsk: t.CanAsk, lines: map[string]int{},
		})
	}
	if err := s.setFlow(in.Flow); err != nil {
		return s, err
	}
	return s, s.Validate()
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		return v[1 : len(v)-1]
	}
	return v
}

func list(v string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(strings.Trim(strings.TrimSpace(v), "[]"), func(r rune) bool { return r == ',' }) {
		if f = unquote(strings.TrimSpace(f)); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func yesNo(v string) (bool, error) {
	switch strings.ToLower(v) {
	case "yes", "true", "on":
		return true, nil
	case "no", "false", "off":
		return false, nil
	}
	return false, fmt.Errorf("want yes or no, got %q", v)
}

func positive(v string, most int) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 || n > most {
		return 0, fmt.Errorf("want a number from 1 to %d, got %q", most, v)
	}
	return n, nil
}

func money(v string) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimPrefix(v, "$"), 64)
	// NaN is not > 0, and no spend reaches infinity.
	if err != nil || !(f > 0) || f > 1e6 {
		return 0, fmt.Errorf("want an amount in dollars, got %q", v)
	}
	return f, nil
}
