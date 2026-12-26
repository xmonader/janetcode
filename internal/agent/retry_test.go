package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

func retryAgent(t *testing.T, f *fake) *Agent {
	t.Helper()
	a, _ := newAgent(t, f, nil)
	a.Log = &session.Memory{}
	return a
}

// userTexts is what the last request held in the user's own words.
func userTexts(req llm.Request) string {
	var sb strings.Builder
	for _, m := range req.Messages {
		if m.Role != llm.RoleUser {
			continue
		}
		for _, b := range m.Blocks {
			sb.WriteString(b.Text + "\n")
		}
	}
	return sb.String()
}

func TestRetryAfterAProviderErrorSendsTheSameHistory(t *testing.T) {
	f := &fake{
		responses: []*llm.Response{toolCall("c1", "read_file", `{"path":"a.txt"}`), nil, text("done")},
		errs:      []error{nil, errors.New("503 overloaded")},
	}
	a := retryAgent(t, f)
	if err := a.Run(context.Background(), "read it", func(Event) {}); err == nil {
		t.Fatal("the turn did not fail")
	}
	evs, emit := collect()
	if err := a.Retry(context.Background(), emit); err != nil {
		t.Fatal(err)
	}
	if got, want := len(f.requests[2].Messages), len(f.requests[1].Messages); got != want {
		t.Fatalf("messages = %d, want %d", got, want)
	}
	if n := strings.Count(userTexts(f.requests[2]), "read it"); n != 1 {
		t.Fatalf("the prompt is in the history %d times", n)
	}
	for _, e := range *evs {
		if e.Kind == EvToolRun {
			t.Fatal("a finished call ran again")
		}
	}
	if err := a.Retryable(); !errors.Is(err, errRetryNothing) {
		t.Fatalf("after a finished retry: %v", err)
	}
}

func TestRetryAfterACancelDoesNotSetThePromptAside(t *testing.T) {
	f := &fake{
		responses: []*llm.Response{nil, text("done"), text("ok")},
		errs:      []error{context.Canceled},
	}
	a := retryAgent(t, f)
	if err := a.Run(context.Background(), "make it", func(Event) {}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := a.Retry(context.Background(), func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(context.Background(), "and then", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if got := userTexts(f.requests[2]); strings.Contains(got, droppedPromptNote) {
		t.Fatalf("the retried prompt was called cancelled:\n%s", got)
	}
}

func TestRetryRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("no turn yet", func(t *testing.T) {
		a := retryAgent(t, &fake{})
		if err := a.Retry(ctx, func(Event) {}); !errors.Is(err, errRetryNothing) {
			t.Fatal(err)
		}
	})
	t.Run("finished turn", func(t *testing.T) {
		a := retryAgent(t, &fake{responses: []*llm.Response{text("hi")}})
		if err := a.Run(ctx, "hello", func(Event) {}); err != nil {
			t.Fatal(err)
		}
		a.AddContext("$ ls\na.txt")
		if err := a.Retryable(); !errors.Is(err, errRetryNothing) {
			t.Fatal(err)
		}
	})
	t.Run("added to a cancelled prompt", func(t *testing.T) {
		a := retryAgent(t, &fake{errs: []error{context.Canceled}})
		_ = a.Run(ctx, "make it", func(Event) {})
		a.AddContext("$ ls\na.txt")
		if err := a.Retryable(); !errors.Is(err, errRetryChanged) {
			t.Fatal(err)
		}
	})
	t.Run("a harness note since", func(t *testing.T) {
		a := retryAgent(t, &fake{
			responses: []*llm.Response{text("hi"), nil},
			errs:      []error{nil, errors.New("boom")},
		})
		_ = a.Run(ctx, "hello", func(Event) {})
		_ = a.Run(ctx, "again", func(Event) {})
		a.setMessages(a.Messages[:2])
		a.AddHarnessContext("The user undid the previous turn.")
		if err := a.Retryable(); !errors.Is(err, errRetryChanged) {
			t.Fatal(err)
		}
	})
}
