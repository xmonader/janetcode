package tui

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/term"

	"github.com/xmonader/janetcode/internal/llm"
)

// copyHarness answers one prompt with reply and records what reaches the
// clipboard.
func copyHarness(t *testing.T, reply string) (*harness, *[]string) {
	t.Helper()
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, reply), StopReason: llm.StopEndTurn})
	h.keys("say it")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	var got []string
	h.m.copyText = func(s string) error { got = append(got, s); return nil }
	return h, &got
}

func runCopy(h *harness, line string) {
	h.m.status = ""
	h.keys(line)
	h.enter()
}

const threeBlocks = "First:\n\n```go\nfmt.Println(1)\n```\n\nThen:\n\n~~~\nline a\nline b\n~~~\n\nAnd finally, indented in a list:\n\n1. run\n   ```sh\n   go test ./...\n   ```\n"

func TestCopyCodeBlock(t *testing.T) {
	h, got := copyHarness(t, threeBlocks)

	runCopy(h, "/copy code")
	if len(*got) != 1 || (*got)[0] != "go test ./..." {
		t.Fatalf("/copy code copied %q, want the last block", *got)
	}
	if h.m.status != "copied code block 3 of 3 (1 line)" {
		t.Fatalf("status = %q", h.m.status)
	}

	runCopy(h, "/copy code 2")
	if len(*got) != 2 || (*got)[1] != "line a\nline b" {
		t.Fatalf("/copy code 2 copied %q", *got)
	}
	if h.m.status != "copied code block 2 of 3 (2 lines)" {
		t.Fatalf("status = %q", h.m.status)
	}

	// Plain /copy is still the whole reply.
	runCopy(h, "/copy")
	if len(*got) != 3 || (*got)[2] != strings.TrimSpace(threeBlocks) {
		t.Fatalf("/copy copied %q", (*got)[len(*got)-1])
	}
}

func TestCopyCodeBlockRefusals(t *testing.T) {
	h, got := copyHarness(t, threeBlocks)
	for _, c := range []struct{ line, want string }{
		{"/copy code 4", "the last reply has 3 code blocks; /copy code takes 1 to 3"},
		{"/copy code 0", "usage: /copy [code [n] | all]"},
		{"/copy code two", "usage: /copy [code [n] | all]"},
		{"/copy code 1 2", "usage: /copy [code [n] | all]"},
		{"/copy everything", "usage: /copy [code [n] | all]"},
	} {
		runCopy(h, c.line)
		if !strings.Contains(plain(h.m.View()), c.want) {
			t.Fatalf("%s: view lacks %q:\n%s", c.line, c.want, plain(h.m.View()))
		}
		if len(*got) != 0 || h.m.status != "" {
			t.Fatalf("%s copied %q (status %q)", c.line, *got, h.m.status)
		}
	}
}

func TestCopyCodeWithoutBlocks(t *testing.T) {
	h, got := copyHarness(t, "no code here, only `inline`")
	runCopy(h, "/copy code")
	if !strings.Contains(plain(h.m.View()), "the last reply has no code blocks") || len(*got) != 0 {
		t.Fatalf("copied %q; view:\n%s", *got, plain(h.m.View()))
	}

	empty := newHarness(t)
	var copied bool
	empty.m.copyText = func(string) error { copied = true; return nil }
	runCopy(empty, "/copy code")
	if !strings.Contains(plain(empty.m.View()), "no assistant reply to copy a code block from") || copied {
		t.Fatalf("copied %v; view:\n%s", copied, plain(empty.m.View()))
	}
}

// With no clipboard helper and no terminal to send OSC 52 to, the block
// is shown so it can still be selected, and the status does not claim a
// copy.
func TestCopyCodeClipboardUnavailable(t *testing.T) {
	if term.IsTerminal(int(os.Stderr.Fd())) {
		t.Skip("stderr is a terminal: OSC 52 would take the text")
	}
	h, _ := copyHarness(t, threeBlocks)
	h.m.copyText = func(string) error { return errors.New("no clipboard helper found") }
	runCopy(h, "/copy code 1")
	view := plain(h.m.View())
	if !strings.Contains(view, "copy (clipboard unavailable): no clipboard helper found") || !strings.Contains(view, "fmt.Println(1)") {
		t.Fatalf("view:\n%s", view)
	}
	if h.m.status != "" {
		t.Fatalf("status = %q", h.m.status)
	}
}
