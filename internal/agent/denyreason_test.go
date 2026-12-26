package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// TestDenyReasonHidesCredential: a reason typed on a denial went to the
// model as typed, past the hold every message goes through.
func TestDenyReasonHidesCredential(t *testing.T) {
	key := "ghp_" + strings.Repeat("z9Y8", 9)
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "write_file", `{"path":"x","content":"1"}`),
		text("ok"),
	}}
	a, _ := newAgent(t, f, reasoning{reason: "use " + key + " instead"})
	var notices []string
	if err := a.Run(context.Background(), "write it", func(ev Event) {
		if ev.Kind == EvNotice {
			notices = append(notices, ev.Text)
		}
	}); err != nil {
		t.Fatal(err)
	}
	msgs := a.MessagesSnapshot()
	r := msgs[len(msgs)-2].Blocks[0]
	if strings.Contains(r.Text, key) || !strings.HasSuffix(r.Text, "The user said: use [redacted] instead") {
		t.Fatalf("tool result = %q", r.Text)
	}
	if got := strings.Join(notices, "\n"); !strings.Contains(got, "GitHub token") || strings.Contains(got, key) {
		t.Fatalf("notices = %q", got)
	}
}
