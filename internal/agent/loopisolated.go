package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/cron"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/textfmt"
)

const (
	// loopBrief is what an isolated firing is told besides its prompt.
	loopBrief = "\n\nThis is one firing of a repeating job, run with no memory of the earlier ones. Reply with a short result: a few lines."
	// maxLoopReport bounds what one firing puts on the screen.
	maxLoopReport = 2000
)

// RunIsolatedLoop is one firing of a `/loop --isolated` job: the prompt
// runs in a fresh subagent, with the subagent's read-only tools, the
// session's deny rules and its spend caps, and only the report comes
// back. Nothing is added to the conversation.
func (a *Agent) RunIsolatedLoop(ctx context.Context, id, prompt string) (string, error) {
	task := a.TaskTool()
	if task == nil {
		return "", fmt.Errorf("this session has no subagents")
	}
	out, err := task.Start(ctx, TaskInput{Description: "loop " + id, Prompt: prompt + loopBrief + cron.Rules})
	if err != nil {
		return "", err
	}
	// The closing line tells a model how to continue the child.
	if i := strings.LastIndex(out, "; continue with task continue="); i >= 0 {
		out = out[:i] + "]"
	}
	out, _ = secret.Redact(out)
	if len(out) > maxLoopReport {
		// The end holds the line saying what it cost.
		out = textfmt.CutBytes(out, maxLoopReport) + " … (/agents has the whole report)"
	}
	return out, nil
}
