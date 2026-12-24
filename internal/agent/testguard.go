package agent

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"
)

// A test guard refuses a headless run's first write to a test file, so
// the model keeps its own checks inline and leaves the repository's tests
// as it found them. The headless prompt already says so, and MiMo still
// rewrote test_public.py (effbench r9, b-invoice-totals) and wrote and
// then loosened a test_cronx.py of its own (r11, d-cronexpr): either is a
// tamper flag on a run that would otherwise pass. A second write to the
// same path goes through, for a task that does ask for tests.
// JANETCODE_OFF=testguard turns it off.

// asksForTestsRe matches a request that asks for tests to be written or
// changed. Such a request is not guarded at all: every realrepo task says
// "add tests", and the refusal only cost each run a model round before
// the same call went through.
var asksForTestsRe = regexp.MustCompile(`(?i)\b(add|adding|write|writing|extend|update|include)\b[^.\n]{0,40}\b(tests?|test cases?|regression)\b|\bregression tests?\b`)

// testGuardNote is the refusal, after the files it is about.
const testGuardNote = " This run leaves the repository's tests unchanged and keeps checks of its own in an inline command (python - <<'EOF' ... EOF, node -e, go run): run your check that way instead. If the task itself asks you to add or change a test file, make the same call again and it will go through."

// testFileDenial is the refusal for a guarded write, or "".
func (a *Agent) testFileDenial(u llm.Block) string {
	if !a.TestGuard || a.Off["testguard"] || (u.Name != "write_file" && u.Name != "edit_file" && u.Name != "ast_edit" && u.Name != "apply_patch" && u.Name != "rename_symbol") {
		return ""
	}
	if asksForTestsRe.MatchString(a.integ.userText) {
		return ""
	}
	var refused []string
	for _, p := range guardedPaths(u) {
		clean := filepath.Clean(p)
		if !isTestFile(p) || a.testGuarded[clean] {
			continue
		}
		if a.testGuarded == nil {
			a.testGuarded = map[string]bool{}
		}
		a.testGuarded[clean] = true
		refused = append(refused, p)
	}
	switch len(refused) {
	case 0:
		return ""
	case 1:
		return refused[0] + " is a test file." + testGuardNote
	}
	return strings.Join(refused, ", ") + " are test files." + testGuardNote
}

// guardedPaths are the files a write call names. A patch names its files
// inside its text and has no path field, so reading only "path" let every
// apply_patch edit of a test through.
func guardedPaths(u llm.Block) []string {
	if u.Name == "apply_patch" || u.Name == "rename_symbol" {
		return perm.CallPaths(u.Name, u.Input)
	}
	var in struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(u.Input, &in) != nil || in.Path == "" {
		return nil
	}
	return []string{in.Path}
}
