package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The recorded failure: the agent wrote a file, ran a formatter, and its
// next write_file was refused as a stranger's edit. A small change made by
// the agent's own command is now shown in that command's output, and the
// write that follows goes through because the agent has seen the change.
func TestCommandChangeIsShownAndThenWritable(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "api.py")
	seen := &Seen{}
	ctx := context.Background()
	bash := Bash{Root: root, Seen: seen}
	write := WriteFile{Root: root, Seen: seen}
	read := ReadFile{Root: root, Seen: seen}
	os.WriteFile(p, []byte("x=1\ny = 2\n"), 0o644)
	if _, err := read.Run(ctx, json.RawMessage(`{"path":"api.py"}`)); err != nil {
		t.Fatal(err)
	}

	out, err := bash.Run(ctx, json.RawMessage(`{"command":"perl -pi -e 's/^x=1/x = 1/' api.py"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"this command changed files you had read", "api.py", "-x=1", "+x = 1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("bash result lacks %q:\n%s", want, out)
		}
	}
	if _, err := write.Run(ctx, json.RawMessage(`{"path":"api.py","content":"x = 1\ny = 3\n"}`)); err != nil {
		t.Fatalf("write after a shown change: %v", err)
	}

	// A command that touches nothing the agent read says nothing.
	out, err = bash.Run(ctx, json.RawMessage(`{"command":"echo hi"}`))
	if err != nil || strings.Contains(out, "changed files") {
		t.Fatalf("quiet command: %q, %v", out, err)
	}
}

// A change too large to show is not hidden by marking the file seen: the
// write is still refused, and the refusal names the command.
func TestLargeCommandChangeStaysRefusedButNamesCommand(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "big.py")
	seen := &Seen{}
	ctx := context.Background()
	bash := Bash{Root: root, Seen: seen}
	write := WriteFile{Root: root, Seen: seen}
	read := ReadFile{Root: root, Seen: seen}
	os.WriteFile(p, []byte(strings.Repeat("line\n", 2000)), 0o644)
	if _, err := read.Run(ctx, json.RawMessage(`{"path":"big.py"}`)); err != nil {
		t.Fatal(err)
	}
	out, err := bash.Run(ctx, json.RawMessage(`{"command":"perl -pi -e 's/line/LINE/' big.py"}`))
	if err != nil || !strings.Contains(out, "big.py: changed, too large to show") {
		t.Fatalf("bash result: %q, %v", out, err)
	}
	_, err = write.Run(ctx, json.RawMessage(`{"path":"big.py","content":"x"}`))
	var pr *ErrPriorRead
	if !errors.As(err, &pr) || pr.Cause != CauseChanged {
		t.Fatalf("write err = %v", err)
	}
	if !strings.Contains(err.Error(), "your own command `perl -pi -e 's/line/LINE/' big.py`") {
		t.Fatalf("refusal does not name the command: %v", err)
	}
	if data, _ := os.ReadFile(p); !strings.HasPrefix(string(data), "LINE") {
		t.Fatal("refused write changed the file")
	}
	// Reading it clears the blame and re-arms the write.
	if _, err := read.Run(ctx, json.RawMessage(`{"path":"big.py"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := write.Run(ctx, json.RawMessage(`{"path":"big.py","content":"x"}`)); err != nil {
		t.Fatal(err)
	}
}

// A user's edit between turns is still reported as a user's edit: the
// command attribution only appears for what a command changed.
func TestOutsideChangeKeepsGenericRefusal(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.py")
	seen := &Seen{}
	ctx := context.Background()
	os.WriteFile(p, []byte("a\n"), 0o644)
	if _, err := (ReadFile{Root: root, Seen: seen}).Run(ctx, json.RawMessage(`{"path":"a.py"}`)); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, []byte("b\n"), 0o644)
	_, err := (WriteFile{Root: root, Seen: seen}).Run(ctx, json.RawMessage(`{"path":"a.py","content":"c"}`))
	if err == nil || !strings.Contains(err.Error(), "the user edited it") || strings.Contains(err.Error(), "your own command") {
		t.Fatalf("err = %v", err)
	}
}

// Many files, a deletion, and a file the agent never read.
func TestCommandChangeListIsBounded(t *testing.T) {
	root := t.TempDir()
	seen := &Seen{}
	ctx := context.Background()
	read := ReadFile{Root: root, Seen: seen}
	for i := 0; i < 12; i++ {
		os.WriteFile(filepath.Join(root, fmt.Sprintf("f%02d.txt", i)), []byte("old\n"), 0o644)
		if _, err := read.Run(ctx, json.RawMessage(fmt.Sprintf(`{"path":"f%02d.txt"}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(root, "unread.txt"), []byte("old\n"), 0o644)
	out, err := (Bash{Root: root, Seen: seen}).Run(ctx, json.RawMessage(`{"command":"perl -pi -e s/old/new/ f*.txt unread.txt; rm f11.txt"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "unread.txt") {
		t.Fatalf("a file never read was reported:\n%s", out)
	}
	if !strings.Contains(out, "(and 4 more changed") {
		t.Fatalf("list not bounded:\n%s", out)
	}
	// f09 was past the listing limit: stale, named, not marked seen.
	_, err = (WriteFile{Root: root, Seen: seen}).Run(ctx, json.RawMessage(`{"path":"f09.txt","content":"z"}`))
	if err == nil || !strings.Contains(err.Error(), "your own command") {
		t.Fatalf("past-limit file: %v", err)
	}
	// f00 was shown: writable.
	if _, err := (WriteFile{Root: root, Seen: seen}).Run(ctx, json.RawMessage(`{"path":"f00.txt","content":"z"}`)); err != nil {
		t.Fatalf("shown file: %v", err)
	}
}

// A nil Seen on the bash tool is off, as for the other tools.
func TestBashWithoutSeenUnchanged(t *testing.T) {
	out, err := (Bash{Root: t.TempDir()}).Run(context.Background(), json.RawMessage(`{"command":"echo hi"}`))
	if err != nil || strings.TrimSpace(out) != "hi" {
		t.Fatalf("%q, %v", out, err)
	}
}
