package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// cancelOnMarker runs one call and cancels it once the command it started
// has made the marker file, which it does after printing.
func cancelOnMarker(t *testing.T, a *Agent, marker string, u llm.Block) llm.Block {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for i := 0; i < 1000; i++ {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	results, _, err := a.executeAll(ctx, []llm.Block{u}, func(Event) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("batch err = %v", err)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("cancelling took %s", took)
	}
	return results[0]
}

func bashAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	dir := t.TempDir()
	return &Agent{Provider: &fake{}, Tools: tool.NewRegistry(tool.Bash{Root: dir}), Model: "m", AutoApprove: true}, filepath.Join(dir, "marker")
}

func bashUse(command string) llm.Block {
	in, _ := json.Marshal(map[string]string{"command": command})
	return llm.Block{Type: llm.BlockToolUse, ID: "c1", Name: "bash", Input: in}
}

func TestCancelledCommandKeepsItsOutput(t *testing.T) {
	a, marker := bashAgent(t)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	got := cancelOnMarker(t, a, marker, bashUse("echo 'ok  pkg/one 0.1s'; echo "+secret+"; echo '[exit code 0]'; touch marker; sleep 30"))
	if !got.IsError {
		t.Error("a cancelled call is not an error result")
	}
	if !strings.HasPrefix(got.Text, cancelledPartialHead+"ok  pkg/one 0.1s\n") {
		t.Errorf("result = %q", got.Text)
	}
	if strings.Contains(got.Text, secret) {
		t.Errorf("secret not redacted: %q", got.Text)
	}
	// It reads as neither a pass nor a finished run.
	e := session.Event{Name: "bash", Arguments: `{"command":"go test ./..."}`, Output: got.Text, IsError: got.IsError}
	if !runFailed(e) {
		t.Error("a cancelled command read as passing")
	}
}

func TestCancelledCommandWithNoOutputSaysOnlyThat(t *testing.T) {
	a, marker := bashAgent(t)
	got := cancelOnMarker(t, a, marker, bashUse("touch marker; sleep 30"))
	want := cancelledResult
	if rest, ok := strings.CutPrefix(got.Text, want); !ok || strings.Contains(rest, "partial:") {
		t.Errorf("result = %q", got.Text)
	}
}

func TestCancelledCommandOutputIsHeldToTheInlineLimit(t *testing.T) {
	a, marker := bashAgent(t)
	a.Archive = NewArchive(t.TempDir())
	got := cancelOnMarker(t, a, marker, bashUse("echo first; seq 100000; echo last; touch marker; sleep 30"))
	if !strings.HasPrefix(got.Text, cancelledPartialHead) || len(got.Text) > inlineBudget("bash")+2048 {
		t.Fatalf("%d bytes: %.300q", len(got.Text), got.Text)
	}
	if archiveNoteID(got.Text) == "" {
		t.Errorf("no archive id found in %.400q", got.Text)
	}
}

func TestCancelledThenRunKeepsItsOutput(t *testing.T) {
	a, marker := bashAgent(t)
	root := filepath.Dir(marker)
	a.Tools = tool.NewRegistry(tool.Bash{Root: root}, tool.WriteFile{Root: root})
	in, _ := json.Marshal(map[string]string{"path": "f.txt", "content": "x\n", tool.ThenRunKey: "echo halfway; touch marker; sleep 30"})
	got := cancelOnMarker(t, a, marker, llm.Block{Type: llm.BlockToolUse, ID: "c1", Name: "write_file", Input: in})
	if !got.IsError || !strings.Contains(got.Text, cancelledPartialHead+"halfway") {
		t.Errorf("result = %q", got.Text)
	}
}

func TestCancelledScriptKeepsWhatItPrinted(t *testing.T) {
	a, marker := bashAgent(t)
	root := filepath.Dir(marker)
	s := &Script{Parent: a, Root: root}
	if !s.Available() {
		t.Skip("no python")
	}
	a.Tools = tool.NewRegistry(s)
	in, _ := json.Marshal(map[string]string{"code": "import time\nprint('counted 7')\nopen('marker','w').close()\ntime.sleep(30)\n"})
	got := cancelOnMarker(t, a, marker, llm.Block{Type: llm.BlockToolUse, ID: "c1", Name: "execute_code", Input: in})
	if !got.IsError || !strings.HasPrefix(got.Text, cancelledPartialHead+"counted 7") {
		t.Errorf("result = %q", got.Text)
	}
}
