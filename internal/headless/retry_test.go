//go:build !windows

package headless

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// /retry in the screen-reader conversation runs the cancelled turn again,
// and is not sent to the model as a prompt.
func TestConverseRetry(t *testing.T) {
	block := &blocking{started: make(chan struct{}, 1)}
	ag := &agent.Agent{Provider: block, Tools: tool.NewRegistry(), Model: "m", Log: &session.Memory{}}
	in, w, _ := os.Pipe()
	defer in.Close()
	defer w.Close()
	var out syncBuf
	intr := make(chan os.Signal, 1)
	done := make(chan error, 1)
	go func() {
		done <- Converse(context.Background(), ConverseOptions{
			Options:    Options{Agent: ag, Stdin: in, Stdout: &out, Cwd: t.TempDir()},
			Interrupts: intr,
		})
	}()
	waitTurn := func() {
		t.Helper()
		select {
		case <-block.started:
		case <-time.After(5 * time.Second):
			t.Fatalf("no model call:\n%s", out.String())
		}
	}
	w.WriteString("wait forever\n")
	waitTurn()
	intr <- os.Interrupt
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), "Type /retry") && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	w.WriteString("/retry\n")
	waitTurn()
	intr <- os.Interrupt
	w.WriteString("/quit\n")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("did not quit:\n%s", out.String())
	}
	if n := len(ag.Messages); n != 1 || strings.Contains(ag.Messages[0].Text(), "/retry") {
		t.Fatalf("history = %+v", ag.Messages)
	}
}
