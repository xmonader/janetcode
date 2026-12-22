package evidence

import (
	"regexp"
	"strings"

	"github.com/xmonader/janetcode/internal/shell"
)

// handedOver are how the bash tool's result begins when the command went
// on running as a background job instead of finishing.
var handedOver = []string{
	"Started background job ",
	"Started interactive job ",
	"Still running after ",
	"Moved to the background as job ",
	"The command is waiting for input. ",
}

// killedRe matches the line the bash tool adds to the output of a command
// it stopped. Such a result carries no exit line.
var killedRe = regexp.MustCompile(`(?m)^\[(?:command timed out after \S+ and was killed\]|inline check stopped: it printed nothing for )`)

// Unfinished says why a bash result is not the end of its command: it
// still runs in the background, or it was killed part way. It is "" for a
// command that ended by itself. Whatever such a command printed first
// (go test's "ok" for the packages it reached) is no result.
func Unfinished(output string) string {
	for _, p := range handedOver {
		if strings.HasPrefix(output, p) {
			return "still running in the background; no result yet"
		}
	}
	if killedRe.MatchString(output) && !exitLineRe.MatchString(output) {
		return "stopped before it finished"
	}
	return ""
}

// failReportRe matches a test runner's own report that tests failed, by
// the shape of the whole line. Loose words are not enough: "0 failed",
// "2 xfailed" and a test named test_failed_login are all green output.
var failReportRe = regexp.MustCompile(`(?m)(^--- FAIL: \S+ \(|^FAIL\t\S|` + // go
	`^(?:=+ )?(?:\d+ \w+, )*[1-9]\d* (?:failed|errors?)(?:, \d+ \w+)* in [\d.]+s|` + // pytest
	`^test result: FAILED\. |` + // cargo
	`^FAILED \((?:failures|errors)=|` + // unittest
	`^Tests:\s+[1-9]\d* failed|` + // jest
	`^\s*[1-9]\d* failing$)`) // mocha

// MaskedFailure reports whether a command that exited 0 hid a red test
// run: something after the check (`; echo $?`, `|| true`) supplied the
// exit code, and the runner itself reported failures. A check whose own
// exit code is the command's is believed whatever it prints.
func MaskedFailure(cmd, output string) bool {
	return failReportRe.MatchString(output) && exitReplaced(cmd)
}

// exitReplaced reports whether the line goes on after one of its checks in
// a way that runs, and exits, whether or not that check passed. A check
// that the line runs again at its end, as in `git stash; go test ./...;
// git stash pop; go test ./...`, was replaced by its own later result.
func exitReplaced(cmd string) bool {
	type check struct {
		seg, rest string
		dir       int // how many times the line changed directory before it
	}
	var checks []check
	rest, dir := cmd, 0
	for _, seg := range shell.Segments(cmd) {
		if i := strings.Index(rest, seg); i >= 0 {
			rest = rest[i+len(seg):]
		}
		if words := shell.Words(seg); len(words) > 0 && (words[0] == "cd" || words[0] == "pushd" || words[0] == "popd") {
			dir++
		}
		if shell.IsCheck(seg) {
			checks = append(checks, check{strings.TrimSpace(seg), rest, dir})
		}
	}
	if len(checks) == 0 {
		return false
	}
	last := checks[len(checks)-1]
	for _, c := range checks {
		repeated := c.seg == last.seg && c.dir == last.dir && c.rest != last.rest
		if goesOn(c.rest) && !(repeated && !goesOn(last.rest)) {
			return true
		}
	}
	return false
}

// goesOn reports whether rest, what follows a command on its line, can run
// after that command failed.
func goesOn(rest string) bool {
	return strings.Contains(rest, "||") || strings.ContainsAny(strings.TrimRight(rest, "; \t\n"), ";\n")
}

// ClassifyCommand is Classify for a finished shell command line, whose
// exit code may not be its check's own (see MaskedFailure).
func ClassifyCommand(cmd string, exit int, output string) Status {
	if exit == 0 && MaskedFailure(cmd, output) {
		return Failed
	}
	return Classify(exit, output, false)
}
