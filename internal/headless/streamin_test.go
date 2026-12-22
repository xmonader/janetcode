package headless

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// lines decodes stdout into objects, by type.
func streamLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var xs []map[string]any
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		xs = append(xs, m)
	}
	return xs
}

func ofType(xs []map[string]any, typ string) []map[string]any {
	var out []map[string]any
	for _, x := range xs {
		if x["type"] == typ {
			out = append(out, x)
		}
	}
	return out
}

func TestStreamInputRunsATurnPerMessage(t *testing.T) {
	f := &fake{responses: []*llm.Response{endTurn("first answer"), endTurn("second answer")}}
	ag := &agent.Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m"}
	in := strings.Join([]string{
		`{"type":"user","text":"one"}`,
		``,
		`not json`,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"two"}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"image","source":{}}]}}`,
	}, "\n")
	var out, errOut bytes.Buffer
	err := Run(context.Background(), Options{Agent: ag, Stdout: &out, Stderr: &errOut, Format: FormatStreamJSON, Input: strings.NewReader(in)})
	if err != nil {
		t.Fatal(err)
	}
	xs := streamLines(t, out.String())
	results := ofType(xs, "result")
	if len(results) != 2 || results[0]["result"] != "first answer" || results[1]["result"] != "second answer" {
		t.Fatalf("results = %v", results)
	}
	// Input is read on its own goroutine, so a bad line is reported when
	// it is read, which may be after the last turn's result. Of the turn's
	// own lines, the result is the last.
	last := xs[len(xs)-1]
	for i := len(xs) - 1; i >= 0 && xs[i]["type"] == "input_error"; i-- {
		last = xs[max(i-1, 0)]
	}
	if last["type"] != "result" {
		t.Fatalf("last turn line is %v, want the result", last)
	}
	bad := ofType(xs, "input_error")
	if len(bad) != 2 || !strings.Contains(bad[0]["text"].(string), "line 3") || !strings.Contains(bad[1]["text"].(string), `"image" is not supported`) {
		t.Fatalf("input errors = %v", bad)
	}
	if len(ag.Messages) != 4 {
		t.Fatalf("history has %d messages, want both turns in one session", len(ag.Messages))
	}
}

// gating answers once ctx ends, or with its text when released.
type gating struct {
	started chan struct{}
	calls   int
}

func (b *gating) Name() string { return "gating" }
func (b *gating) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	b.calls++
	if b.calls == 1 {
		close(b.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	emit(llm.Event{Type: llm.EventTextDelta, Text: "after the interrupt"})
	return endTurn("after the interrupt"), nil
}

// An interrupt ends the running turn, not the session: the next message
// still runs, and the process exits cleanly at EOF.
func TestStreamInputInterruptCancelsOnlyTheTurn(t *testing.T) {
	p := &gating{started: make(chan struct{})}
	ag := &agent.Agent{Provider: p, Tools: tool.NewRegistry(), Model: "m"}
	pr, pw := io.Pipe()
	var out, errOut syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), Options{Agent: ag, Stdout: &out, Stderr: &errOut, Format: FormatStreamJSON, Input: pr})
	}()
	io.WriteString(pw, `{"type":"user","text":"slow"}`+"\n")
	select {
	case <-p.started:
	case <-time.After(5 * time.Second):
		t.Fatal("first turn never started")
	}
	io.WriteString(pw, `{"type":"control_request","request_id":"r1","request":{"subtype":"interrupt"}}`+"\n")
	io.WriteString(pw, `{"type":"user","text":"next"}`+"\n")
	pw.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end at EOF")
	}
	xs := streamLines(t, out.String())
	results := ofType(xs, "result")
	if len(results) != 2 {
		t.Fatalf("results = %v", results)
	}
	if results[0]["is_error"] != true || !strings.Contains(results[0]["error"].(string), "interrupted") || results[0]["exit_code"].(float64) != ExitCancelled {
		t.Fatalf("first result = %v", results[0])
	}
	if results[1]["is_error"] != false || results[1]["result"] != "after the interrupt" {
		t.Fatalf("second result = %v", results[1])
	}
	acks := ofType(xs, "control_response")
	if len(acks) != 1 || acks[0]["id"] != "r1" || acks[0]["text"] != "interrupted the running turn" {
		t.Fatalf("acks = %v", acks)
	}
}

// The reader handles an interrupt at once, while the message before it may
// still be waiting for its turn to start. The interrupt found no turn, was
// dropped, and the turn it was sent for ran to its end.
func TestStreamInputInterruptRightBehindAMessageCancelsIt(t *testing.T) {
	interrupt := `{"type":"control_request","request_id":"r1","request":{"subtype":"interrupt"}}`
	for name, c := range map[string]struct {
		prompt string
		lines  []string
	}{
		"message": {"", []string{`{"type":"user","text":"slow"}`, interrupt, `{"type":"user","text":"next"}`}},
		"-p":      {"slow", []string{interrupt, `{"type":"user","text":"next"}`}},
	} {
		// All lines are there from the start, so which goroutine is first
		// varies: it is the race, and every order must end the same.
		for range 20 {
			p := &interruptible{}
			ag := &agent.Agent{Provider: p, Tools: tool.NewRegistry(), Model: "m"}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			var out, errOut syncBuffer
			err := Run(ctx, Options{Agent: ag, Prompt: c.prompt, Stdout: &out, Stderr: &errOut, Format: FormatStreamJSON, Input: strings.NewReader(strings.Join(c.lines, "\n"))})
			timedOut := ctx.Err() != nil
			cancel()
			xs := streamLines(t, out.String())
			if timedOut {
				t.Fatalf("%s: the interrupted turn was still running after 5 s; ack %v", name, ofType(xs, "control_response"))
			}
			results := ofType(xs, "result")
			if err != nil || len(results) != 2 {
				t.Fatalf("%s: err %v, results %v", name, err, results)
			}
			if results[0]["exit_code"].(float64) != ExitCancelled || results[1]["result"] != "answer to next" {
				t.Fatalf("%s: results = %v", name, results)
			}
		}
	}
}

// interruptible never answers "slow", and answers anything else.
type interruptible struct{}

func (interruptible) Name() string { return "interruptible" }
func (interruptible) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	last := req.Messages[len(req.Messages)-1]
	text := last.Blocks[len(last.Blocks)-1].Text
	if text == "slow" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	emit(llm.Event{Type: llm.EventTextDelta, Text: "answer to next"})
	return endTurn("answer to next"), nil
}

// Behind an answered message there is nothing to interrupt, and the
// interrupt is not kept for a message that comes later.
func TestStreamInputInterruptBetweenTurnsIsNotKept(t *testing.T) {
	ag := &agent.Agent{Provider: &fake{responses: []*llm.Response{endTurn("one"), endTurn("two")}}, Tools: tool.NewRegistry(), Model: "m"}
	pr, pw := io.Pipe()
	var out, errOut syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), Options{Agent: ag, Stdout: &out, Stderr: &errOut, Format: FormatStreamJSON, Input: pr})
	}()
	wait := func(what string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), what); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no %s in %s", what, out.String())
			}
		}
	}
	io.WriteString(pw, `{"type":"user","text":"a"}`+"\n")
	wait(`"type":"result"`)
	io.WriteString(pw, `{"type":"control","subtype":"interrupt"}`+"\n")
	wait("no turn was running")
	io.WriteString(pw, `{"type":"user","text":"b"}`+"\n")
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if rs := ofType(streamLines(t, out.String()), "result"); len(rs) != 2 || rs[1]["result"] != "two" || rs[1]["is_error"] != false {
		t.Fatalf("results = %v", rs)
	}
}

func TestStreamInputEmptyStillEndsWithAResult(t *testing.T) {
	ag := &agent.Agent{Provider: &fake{}, Tools: tool.NewRegistry(), Model: "m"}
	var out, errOut bytes.Buffer
	if err := Run(context.Background(), Options{Agent: ag, Stdout: &out, Stderr: &errOut, Format: FormatStreamJSON, Input: strings.NewReader("")}); err != nil {
		t.Fatal(err)
	}
	if xs := streamLines(t, out.String()); len(xs) != 1 || xs[0]["type"] != "result" {
		t.Fatalf("out = %q", out.String())
	}
}

func TestStreamInputNeedsStreamOutput(t *testing.T) {
	ag := &agent.Agent{Provider: &fake{}, Tools: tool.NewRegistry(), Model: "m"}
	var out, errOut bytes.Buffer
	err := Run(context.Background(), Options{Agent: ag, Stdout: &out, Stderr: &errOut, Format: FormatJSON, Input: strings.NewReader("")})
	if ExitCode(err) != ExitBadInput {
		t.Fatalf("err = %v", err)
	}
}

func TestOverlongInputLineIsSkipped(t *testing.T) {
	big := `{"type":"user","text":"` + strings.Repeat("x", maxInputLine) + `"}` + "\n"
	br := bufio.NewReaderSize(strings.NewReader(big+`{"type":"user","text":"ok"}`), 64<<10)
	if _, err := readLine(br); err != errLineTooLong {
		t.Fatalf("err = %v", err)
	}
	line, err := readLine(br)
	if err != io.EOF || string(line) != `{"type":"user","text":"ok"}` {
		t.Fatalf("next line = %q, %v", line, err)
	}
}

func TestParseInputFormat(t *testing.T) {
	for in, want := range map[string]InputFormat{"": InputText, "text": InputText, "stream-json": InputStreamJSON} {
		if got, err := ParseInputFormat(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	if _, err := ParseInputFormat("xml"); err == nil {
		t.Error("xml accepted")
	}
}
