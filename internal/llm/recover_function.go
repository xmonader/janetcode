package llm

import (
	"encoding/json"
	"regexp"
	"strings"
)

// The function-style dialect Qwen and Hermes models write as text when a
// vLLM or Ollama server does not parse it into a call:
//
//	<function=NAME><parameter=KEY>value</parameter></function>
//
// It is often wrapped in <tool_call>…</tool_call>. A value is free text,
// so it may itself quote a call (a write_file documenting the dialect);
// parameter tags are therefore paired by depth, and whatever a closed
// value contains is part of that value and never a call of its own.
// Idea from qwengo 07954c9.

var (
	functionOpenRe = regexp.MustCompile(`<function=["']?([^\s<>"'=]+)["']?\s*>`)
	paramOpenRe    = regexp.MustCompile(`^\s*<parameter=["']?([^\s<>"'=]+)["']?\s*>`)
)

const (
	paramClose    = "</parameter>"
	functionClose = "</function>"
)

type functionSpan struct {
	start, end int
	call       RecoveredCall
}

// functionCalls finds the complete function-style calls in text, outside
// code fences and outside the value of any other call.
func functionCalls(text string, fences fenced) []functionSpan {
	var out []functionSpan
	for from := 0; from < len(text); {
		loc := functionOpenRe.FindStringSubmatchIndex(text[from:])
		if loc == nil {
			break
		}
		start, bodyAt := from+loc[0], from+loc[1]
		name := text[from+loc[2] : from+loc[3]]
		if fences.covers(start) {
			from = bodyAt
			continue
		}
		args, end, ok := functionBody(text, bodyAt)
		if !ok {
			from = bodyAt // rescan: a complete call it swallowed still counts
			continue
		}
		raw, err := json.Marshal(args)
		if err != nil {
			from = bodyAt
			continue
		}
		out = append(out, functionSpan{start, end, RecoveredCall{Name: name, Input: raw}})
		from = end
	}
	return out
}

// functionBody reads the parameters after a <function=…> tag up to its
// closing tag. end is just past </function>.
func functionBody(text string, at int) (args map[string]any, end int, ok bool) {
	args = map[string]any{}
	for {
		rest := text[at:]
		if t := strings.TrimLeft(rest, " \t\r\n"); strings.HasPrefix(t, functionClose) {
			return args, at + (len(rest) - len(t)) + len(functionClose), true
		}
		m := paramOpenRe.FindStringSubmatchIndex(rest)
		if m == nil {
			return nil, 0, false
		}
		valStart := at + m[1]
		valEnd, next, closed := paramValueEnd(text, valStart)
		if !closed {
			return nil, 0, false
		}
		args[rest[m[2]:m[3]]] = functionParamValue(text[valStart:valEnd])
		at = next
	}
}

// paramValueEnd finds the </parameter> that closes a value starting at
// from, counting nested <parameter=…> opens so a quoted call stays inside.
func paramValueEnd(text string, from int) (valEnd, next int, ok bool) {
	depth := 1
	for i := from; i < len(text); i++ {
		if text[i] != '<' {
			continue
		}
		switch {
		case strings.HasPrefix(text[i:], paramClose):
			depth--
			if depth == 0 {
				return i, i + len(paramClose), true
			}
			i += len(paramClose) - 1
		case strings.HasPrefix(text[i:], "<parameter="):
			if paramOpenRe.MatchString(text[i:]) {
				depth++
			}
		}
	}
	return 0, 0, false
}

// functionParamValue drops the one newline the dialect puts after the
// open tag and before the close tag and keeps the rest verbatim; this
// dialect does not escape XML. An object or array value is parsed.
func functionParamValue(v string) any {
	v = strings.TrimPrefix(v, "\n")
	v = strings.TrimSuffix(v, "\n")
	if t := strings.TrimSpace(v); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		var parsed any
		if json.Unmarshal([]byte(t), &parsed) == nil {
			return parsed
		}
	}
	return v
}
