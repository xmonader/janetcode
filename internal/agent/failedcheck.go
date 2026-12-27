package agent

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/xmonader/janetcode/internal/evidence"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

// failedCheck is the red check a correction names, so the model does not
// have to guess which of the turn's commands is meant.
type failedCheck struct {
	command string
	exit    int    // evidence.ExitUnknown when none was recorded
	line    string // the first line of its output that says what failed
	others  int    // further checks that are also still failing
}

// Both clips keep the correction to a few lines.
const (
	failedCommandLen = 200
	failedLineLen    = 200
)

var (
	ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	// failureLineRe matches a line that reports what went wrong.
	failureLineRe = regexp.MustCompile(`--- FAIL|\bFAIL(ED)?\b|(?i:\berror:|^error\b|\bError \d|\w(Error|Exception):|\bpanic\b|\bfatal\b|undefined reference|\bundefined:|command not found|\b[1-9]\d* (failed|failing)\b)`)
)

// newFailedCheck describes the red run of cmd. The command and its output
// are untrusted: secrets are redacted before anything is cut out of them,
// and harness delimiters are escaped after.
func newFailedCheck(cmd string, run checkRun, others int) failedCheck {
	cmd, _ = secret.Redact(cmd)
	out, _ := secret.Redact(run.output)
	return failedCheck{
		command: tool.EscapeDelimiters(clipMiddle(printable(cmd), failedCommandLen)),
		exit:    run.exit,
		line:    tool.EscapeDelimiters(textfmt.Clip(failureLine(out), failedLineLen)),
		others:  others,
	}
}

// failureLine is the first line of output that reports a failure, else
// the last line printed. The bash tool's exit line and anything after it
// are the harness's words, not the command's.
func failureLine(out string) string {
	if m := reExitCode.FindAllStringIndex(out, -1); len(m) > 0 {
		out = out[:m[len(m)-1][0]]
	}
	last := ""
	for _, l := range strings.FieldsFunc(out, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if l = printable(l); l == "" {
			continue
		}
		if failureLineRe.MatchString(l) {
			return l
		}
		last = l
	}
	return last
}

// printable folds s onto one line without terminal escapes or other
// control characters.
func printable(s string) string {
	s = strings.Join(strings.Fields(ansiRe.ReplaceAllString(s, "")), " ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// clipMiddle shortens s to n runes keeping both ends: a long command
// often opens with a heredoc and runs its check last.
func clipMiddle(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	head := n / 2
	return string(r[:head]) + "…" + string(r[len(r)-(n-head-1):])
}

// describe is the check as the correction states it, "" when there is no
// command to name.
func (f failedCheck) describe() string {
	if f.command == "" {
		return ""
	}
	var how string
	switch f.exit {
	case evidence.ExitUnknown:
		how = "exit code not recorded"
	case evidence.ExitTimeout:
		how = fmt.Sprintf("exit %d (cut off by a time limit)", f.exit)
	case 0:
		how = "exit 0, though its output reports failing tests"
	default:
		how = fmt.Sprintf("exit %d", f.exit)
	}
	line := f.line
	if line == "" {
		line = "no output"
	}
	s := fmt.Sprintf("The failing check: %s\nIt ended with %s: %s\n", f.command, how, line)
	if f.others == 1 {
		s += "1 other check is also still failing.\n"
	} else if f.others > 1 {
		s += fmt.Sprintf("%d other checks are also still failing.\n", f.others)
	}
	return s
}
