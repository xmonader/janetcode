package headless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

func TestParseFormat(t *testing.T) {
	for _, ok := range []string{"", "text", "json", "stream-json"} {
		if _, err := ParseFormat(ok); err != nil {
			t.Errorf("ParseFormat(%q) = %v", ok, err)
		}
	}
	if _, err := ParseFormat("yaml"); err == nil {
		t.Fatal("an unknown format must be refused")
	}
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{nil, ExitOK},
		{errors.New("something"), ExitOther},
		{context.Canceled, ExitCancelled},
		{fmt.Errorf("wrapped: %w", context.Canceled), ExitCancelled},
		{fmt.Errorf("%w: spent $1", ErrBudget), ExitBudget},
		{fmt.Errorf("turn: %w", agent.ErrMaxIterations), ExitTurnLimit},
		{fmt.Errorf("%w: two prompts", ErrBadInput), ExitBadInput},
		{fmt.Errorf("%w: %v", ErrConfig, errors.New("bad json")), ExitConfig},
		{fmt.Errorf("%w: unknown provider %q", config.ErrBadConfig, "nope"), ExitConfig},
		{fmt.Errorf("x: %w", llm.ErrNoAPIKey), ExitAuth},
		{fmt.Errorf("x: %w", config.ErrNoCredentials), ExitAuth},
		{errors.New("provider refused (HTTP 401)"), ExitAuth},
		{errors.New("provider refused (HTTP 403)"), ExitAuth},
	}
	for _, c := range cases {
		if got := ExitCode(c.err); got != c.want {
			t.Errorf("ExitCode(%v) = %d, want %d", c.err, got, c.want)
		}
	}
}

// fakeAgentEvents replays a run's events through the recorder.
func replay(r *recorder, events ...agent.Event) {
	for _, e := range events {
		r.event(e)
	}
}

func call(id, name string) *agent.ToolCall {
	return &agent.ToolCall{ID: id, Name: name, Input: json.RawMessage(`{"command":"go test"}`)}
}

func TestRecorderBuildsTheResultEnvelope(t *testing.T) {
	var out strings.Builder
	opts := Options{Stdout: &out, Agent: &agent.Agent{Model: "m", Price: &llm.Price{Input: 1, Output: 2}}}
	r := newRecorder(opts, FormatJSON)
	replay(r,
		agent.Event{Kind: agent.EvText, Text: "the "},
		agent.Event{Kind: agent.EvText, Text: "answer"},
		agent.Event{Kind: agent.EvToolRun, Call: call("t1", "bash")},
		agent.Event{Kind: agent.EvToolResult, Call: call("t1", "bash"), Output: "ok", Duration: time.Second},
		agent.Event{Kind: agent.EvToolRun, Call: call("t2", "write_file")},
		agent.Event{Kind: agent.EvToolResult, Call: call("t2", "write_file"), Output: agent.DeniedMessage + " no", IsError: true},
		agent.Event{Kind: agent.EvVerdict, Text: "tests pass"},
		agent.Event{Kind: agent.EvTurnDone, Usage: llm.Usage{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 20, CacheWriteTokens: 10}, StopReason: llm.StopEndTurn},
	)
	res := r.result(nil, nil)
	if res.Type != CLIResultType || res.Harness != "janetcode" {
		t.Fatalf("envelope identity = %+v", res)
	}
	if res.Result != "the answer" {
		t.Errorf("result = %q", res.Result)
	}
	if res.Usage.InputTokens != 1000 || res.Usage.OutputTokens != 500 || res.Usage.CacheReadTokens != 20 || res.Usage.CacheWriteTokens != 10 {
		t.Errorf("usage = %+v", res.Usage)
	}
	if res.ToolCalls != 2 || res.PermissionDenials != 1 || res.NumTurns != 1 {
		t.Errorf("counts: tools=%d denials=%d turns=%d", res.ToolCalls, res.PermissionDenials, res.NumTurns)
	}
	if res.Verdict != "tests pass" {
		t.Errorf("verdict = %q", res.Verdict)
	}
	// 1000/1e6*1 + 500/1e6*2 = 0.002
	if res.CostUSD < 0.0019 || res.CostUSD > 0.0021 || res.CostSource != "list price" {
		t.Errorf("cost = %v (%s)", res.CostUSD, res.CostSource)
	}
	if res.IsError || res.ExitCode != ExitOK {
		t.Errorf("clean run reported as an error: %+v", res)
	}

	// An unpriced model says so rather than reporting zero as a fact.
	r2 := newRecorder(Options{Stdout: &out, Agent: &agent.Agent{}}, FormatJSON)
	if got := r2.result(nil, nil).CostSource; got != "unpriced" {
		t.Errorf("cost source = %q", got)
	}
}

// A turn's text written by two model calls, a tool between them, came
// out as one run-on sentence: "I'll list the files.The files are …"
// (live on the Anthropic path, 2026-09-29).
func TestResultSeparatesTextOfLaterModelCalls(t *testing.T) {
	var out strings.Builder
	r := newRecorder(Options{Stdout: &out, Agent: &agent.Agent{}}, FormatJSON)
	var seps []string
	for _, e := range []agent.Event{
		{Kind: agent.EvText, Text: "I'll list the files."},
		{Kind: agent.EvToolRun, Call: call("t1", "list_dir")},
		{Kind: agent.EvToolResult, Call: call("t1", "list_dir"), Output: "a.go"},
		{Kind: agent.EvText, Text: "The files are "},
		{Kind: agent.EvText, Text: "a.go."},
		{Kind: agent.EvTurnDone, StopReason: llm.StopEndTurn},
	} {
		if s := r.event(e); s != "" {
			seps = append(seps, s)
		}
	}
	if got := r.result(nil, nil).Result; got != "I'll list the files.\n\nThe files are a.go." {
		t.Fatalf("result = %q", got)
	}
	if len(seps) != 1 {
		t.Fatalf("text mode separators = %q, want one", seps)
	}
}

func TestResultCarriesTheError(t *testing.T) {
	var out strings.Builder
	r := newRecorder(Options{Stdout: &out}, FormatJSON)
	res := r.result(nil, fmt.Errorf("turn: %w", agent.ErrMaxIterations))
	if !res.IsError || res.ExitCode != ExitTurnLimit || !strings.Contains(res.Error, "iterations") {
		t.Fatalf("res = %+v", res)
	}
}

func TestJSONFormatPrintsOneObject(t *testing.T) {
	var out strings.Builder
	r := newRecorder(Options{Stdout: &out}, FormatJSON)
	replay(r, agent.Event{Kind: agent.EvText, Text: "hi"},
		agent.Event{Kind: agent.EvTurnDone, Usage: llm.Usage{InputTokens: 3}})
	r.finish(nil, nil)
	var res CLIResult
	if err := json.Unmarshal([]byte(out.String()), &res); err != nil {
		t.Fatalf("stdout is not one object: %v\n%s", err, out.String())
	}
	if res.Result != "hi" {
		t.Fatalf("res = %+v", res)
	}
}

func TestStreamJSONPrintsOneObjectPerLine(t *testing.T) {
	var out strings.Builder
	r := newRecorder(Options{Stdout: &out}, FormatStreamJSON)
	replay(r,
		agent.Event{Kind: agent.EvText, Text: "hi"},
		agent.Event{Kind: agent.EvToolRun, Call: call("t1", "bash")},
		agent.Event{Kind: agent.EvToolResult, Call: call("t1", "bash"), Output: "ok"},
		agent.Event{Kind: agent.EvNotice, Text: "a notice"},
		agent.Event{Kind: agent.EvVerdict, Text: "tests pass"},
		agent.Event{Kind: agent.EvTurnDone, Usage: llm.Usage{InputTokens: 3}},
	)
	r.finish(nil, nil)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("%d lines, want 7:\n%s", len(lines), out.String())
	}
	var kinds []string
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("line is not JSON: %q", l)
		}
		kinds = append(kinds, m["type"].(string))
	}
	want := "text tool_start tool_result notice verdict turn_done result"
	if strings.Join(kinds, " ") != want {
		t.Fatalf("kinds = %v, want %s", kinds, want)
	}
	// The last line is the same envelope json mode prints.
	var res CLIResult
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &res); err != nil || res.Harness != "janetcode" {
		t.Fatalf("last line = %q %v", lines[len(lines)-1], err)
	}
}

// A retry that succeeded is a line of the stream and a count in the
// result: the countdown that was shown while it happened is gone, and
// the run otherwise looks like one that never had to wait.
func TestStreamJSONReportsARetry(t *testing.T) {
	var out strings.Builder
	r := newRecorder(Options{Stdout: &out}, FormatStreamJSON)
	replay(r,
		agent.Event{Kind: agent.EvRetry, Text: "retried 2× · rate limited · waited 1.5s",
			Retry: &llm.Retry{Attempts: 2, Reason: "rate limited", Wait: 1500 * time.Millisecond}},
		agent.Event{Kind: agent.EvText, Text: "hi"},
		agent.Event{Kind: agent.EvTurnDone, Usage: llm.Usage{InputTokens: 3}},
	)
	r.finish(nil, nil)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("line is not JSON: %q", lines[0])
	}
	if first["type"] != "retry" || first["attempts"] != 2.0 || first["wait_ms"] != 1500.0 || first["text"] != "rate limited" {
		t.Fatalf("retry line = %v", first)
	}
	var res CLIResult
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &res); err != nil {
		t.Fatal(err)
	}
	if res.Retries != 1 {
		t.Fatalf("retries = %d, want 1", res.Retries)
	}
}

// A consumer of stream-json pairs results with starts by id. Some calls
// never run -- refused by a permission rule, hidden by read-only mode,
// stopped by the budget, naming a tool that does not exist -- and the
// loop emits a result for them with no EvToolRun, because nothing was
// about to execute. The stream still has to be well formed.
func TestStreamJSONPairsEveryResultWithAStart(t *testing.T) {
	var out strings.Builder
	r := newRecorder(Options{Stdout: &out}, FormatStreamJSON)
	replay(r,
		// Refused by a rule: a result and no run.
		agent.Event{Kind: agent.EvToolResult, Call: call("t1", "bash"),
			Output: "Denied by permission rule bash(*).", IsError: true, Denied: true},
		// A call that did run, the ordinary way.
		agent.Event{Kind: agent.EvToolRun, Call: call("t2", "read_file")},
		agent.Event{Kind: agent.EvToolResult, Call: call("t2", "read_file"), Output: "ok"},
		agent.Event{Kind: agent.EvTurnDone},
	)
	r.finish(nil, nil)
	started, ended := map[string]bool{}, map[string]bool{}
	var starts int
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("line is not JSON: %q", l)
		}
		switch m["type"] {
		case "tool_start":
			starts++
			started[m["id"].(string)] = true
		case "tool_result":
			id := m["id"].(string)
			if !started[id] {
				t.Fatalf("result for %q with no start", id)
			}
			ended[id] = true
		}
	}
	if starts != 2 || len(ended) != 2 {
		t.Fatalf("%d starts, %d results", starts, len(ended))
	}
	// The refusal is counted, whichever gate wrote it: only the
	// interactive approver's wording used to be recognised, so a --deny
	// rule produced a run reporting no denials at all.
	if got := r.result(nil, nil).PermissionDenials; got != 1 {
		t.Fatalf("permission_denials = %d, want 1", got)
	}
}

// Text mode is unchanged: nothing JSON-shaped reaches stdout from here.
func TestTextFormatWritesNoEnvelope(t *testing.T) {
	var out strings.Builder
	r := newRecorder(Options{Stdout: &out}, FormatText)
	replay(r, agent.Event{Kind: agent.EvTurnDone})
	r.finish(nil, nil)
	if out.String() != "" {
		t.Fatalf("text mode wrote %q", out.String())
	}
	if !r.text() {
		t.Fatal("text mode should ask the caller to print")
	}
}

// A run that ends inside a turn -- on the budget, on an error -- still
// paid for the calls it made, and the envelope has to say so. The
// recorder only sees usage at EvTurnDone, which such a run never
// reaches, so the figure comes from the agent's own counter.
func TestEnvelopeReportsUsageOfAnUnfinishedTurn(t *testing.T) {
	ag := &agent.Agent{Model: "m", Price: &llm.Price{Input: 3, Output: 15}}
	ag.Usage = llm.Usage{InputTokens: 1000, OutputTokens: 2000}
	r := newRecorder(Options{Stdout: io.Discard, Agent: ag}, FormatJSON)
	res := r.result(ag, fmt.Errorf("%w: spent it all", ErrBudget))
	if res.Usage.InputTokens != 1000 || res.Usage.OutputTokens != 2000 {
		t.Fatalf("usage = %+v", res.Usage)
	}
	if res.CostUSD == 0 || res.CostSource != "list price" {
		t.Fatalf("cost = %v (%s)", res.CostUSD, res.CostSource)
	}
	if res.ExitCode != ExitBudget {
		t.Fatalf("exit = %d", res.ExitCode)
	}
}

// A retried call replaces the partial deltas the dead attempt streamed:
// the recorder must drop them, or the answer reads "half anfull answer".
func TestDiscardResetsTheTurnText(t *testing.T) {
	var out bytes.Buffer
	r := newRecorder(Options{Stdout: &out}, FormatStreamJSON)
	r.event(agent.Event{Kind: agent.EvText, Text: "half an "})
	r.event(agent.Event{Kind: agent.EvDiscard})
	r.event(agent.Event{Kind: agent.EvText, Text: "whole answer"})
	r.event(agent.Event{Kind: agent.EvTurnDone, Usage: llm.Usage{InputTokens: 1, OutputTokens: 1}})
	if r.answer != "whole answer" {
		t.Fatalf("answer = %q", r.answer)
	}
	// The stream already carried "half an " as a text line, and a line
	// cannot be taken back: a consumer concatenating text deltas read
	// "half an whole answer" with nothing in the stream to say the first
	// part was void. The discard is a line of its own.
	var types []string
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var e struct{ Type string }
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		types = append(types, e.Type)
	}
	if got := strings.Join(types, ","); got != "text,discard,text,turn_done" {
		t.Fatalf("stream = %s, want text,discard,text,turn_done", got)
	}
}

// A discard voids the message that was streaming, not the ones the turn
// had already finished: the result used to lose everything said before the
// tool calls that preceded a dropped connection.
func TestDiscardKeepsTheTurnsFinishedMessages(t *testing.T) {
	call := &agent.ToolCall{ID: "c1", Name: "bash"}
	first := []agent.Event{
		{Kind: agent.EvText, Text: "The bug is in parse.go."}, {Kind: agent.EvTextBlockDone},
		{Kind: agent.EvToolRun, Call: call}, {Kind: agent.EvToolResult, Call: call},
	}
	for name, cut := range map[string][]agent.Event{
		"cut after some text":  {{Kind: agent.EvText, Text: "I fix"}, {Kind: agent.EvDiscard}},
		"cut while thinking":   {{Kind: agent.EvThinking, Text: "hm"}, {Kind: agent.EvDiscard}},
		"cut before it spoke":  {{Kind: agent.EvDiscard}},
		"cut twice in one row": {{Kind: agent.EvText, Text: "I"}, {Kind: agent.EvDiscard}, {Kind: agent.EvText, Text: "I fix"}, {Kind: agent.EvDiscard}},
	} {
		r := newRecorder(Options{Stdout: io.Discard}, FormatJSON)
		for _, e := range append(append(append([]agent.Event{}, first...), cut...),
			agent.Event{Kind: agent.EvText, Text: "I fixed it."}, agent.Event{Kind: agent.EvTextBlockDone}, agent.Event{Kind: agent.EvTurnDone}) {
			r.event(e)
		}
		if want := "The bug is in parse.go.\n\nI fixed it."; r.answer != want {
			t.Errorf("%s: answer = %q, want %q", name, r.answer, want)
		}
	}
}

// The routing evidence (github issue #4) reaches a headless reader: every
// detoured model call is one entry in the result's routes, main calls are
// not listed, and a run that never left its own model omits the field.
func TestResultCarriesRoutingEvidence(t *testing.T) {
	asst := func(step int, route, slot, model string) session.Event {
		return session.Event{Type: session.TypeAssistant, Turn: 1, Step: step,
			Slot: slot, Route: route, Model: model, Provider: "openrouter",
			RouteWhy: "the previous step was a clean, mechanical batch"}
	}
	ag := &agent.Agent{Model: "main-model", Log: &session.Memory{Ev: []session.Event{
		asst(1, "", "main", "main-model"),
		asst(2, "route", "cheap", "cheap-model"),
		asst(3, "escalate", "strong", "strong-model"),
	}}}
	r := newRecorder(Options{Stdout: io.Discard, Agent: ag}, FormatJSON)
	res := r.result(ag, nil)
	if len(res.Routes) != 2 {
		t.Fatalf("routes = %+v, want the two detours and no main entry", res.Routes)
	}
	if res.Routes[0].Slot != "cheap" || res.Routes[0].Route != "route" || res.Routes[0].Why == "" {
		t.Fatalf("route evidence = %+v", res.Routes[0])
	}
	if res.Routes[1].Slot != "strong" || res.Routes[1].Route != "escalate" {
		t.Fatalf("escalation evidence = %+v", res.Routes[1])
	}
	main := &agent.Agent{Model: "main-model", Log: &session.Memory{Ev: []session.Event{
		asst(1, "", "main", "main-model"),
	}}}
	res = newRecorder(Options{Stdout: io.Discard, Agent: main}, FormatJSON).result(main, nil)
	if res.Routes != nil {
		t.Fatalf("a run on one model must omit routes, got %+v", res.Routes)
	}
}

// A model priced by prompt size is billed per call: a 100k call and a
// 300k call are not two 200k ones. The envelope's cost, and the figure
// --max-cost compares, have to come from the calls, not their total.
func TestEnvelopePricesTieredModelPerCall(t *testing.T) {
	price := &llm.Price{Input: 0.4, Output: 1.6, Tiers: []llm.PriceTier{
		{MaxPrompt: 256_000, Input: 0.4, Output: 1.6},
		{MaxPrompt: 1_000_000, Input: 1.2, Output: 4.8},
	}}
	f := &fake{responses: []*llm.Response{
		{Message: llm.TextMessage(llm.RoleAssistant, "a"), StopReason: llm.StopEndTurn, Usage: llm.Usage{InputTokens: 100_000, OutputTokens: 1000}},
		{Message: llm.TextMessage(llm.RoleAssistant, "b"), StopReason: llm.StopEndTurn, Usage: llm.Usage{InputTokens: 300_000, OutputTokens: 1000}},
	}}
	ag := &agent.Agent{Provider: f, Model: "m", Price: price}
	for _, p := range []string{"one", "two"} {
		if err := ag.Run(context.Background(), p, nil); err != nil {
			t.Fatal(err)
		}
	}
	want := (0.1*0.4 + 0.001*1.6) + (0.3*1.2 + 0.001*4.8)
	r := newRecorder(Options{Stdout: io.Discard, Agent: ag}, FormatJSON)
	res := r.result(ag, nil)
	if d := res.CostUSD - want; d < -1e-9 || d > 1e-9 || res.CostSource != "list price" {
		t.Fatalf("result cost = %v (%s), want %v", res.CostUSD, res.CostSource, want)
	}
	if spent, ok := r.spentUSD(ag); !ok || spent-want > 1e-9 || want-spent > 1e-9 {
		t.Fatalf("spentUSD = %v %v, want %v", spent, ok, want)
	}
}

// fullDisk refuses every write past the first room bytes, as /dev/full and
// a full file system do.
type fullDisk struct{ room int }

func (d *fullDisk) Write(p []byte) (int, error) {
	if len(p) > d.room {
		n := d.room
		d.room = 0
		return n, &os.PathError{Op: "write", Path: "/dev/stdout", Err: syscall.ENOSPC}
	}
	d.room -= len(p)
	return len(p), nil
}

// A run whose answer never reached stdout exited 0, so the script reading
// it took an empty file for the answer.
func TestOutputThatCannotBeWrittenFailsTheRun(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`)
	for name, c := range map[string]struct {
		format Format
		input  string
		schema json.RawMessage
		room   int
	}{
		"text":                      {format: FormatText},
		"text, part written":        {format: FormatText, room: 3},
		"json":                      {format: FormatJSON},
		"stream-json":               {format: FormatStreamJSON},
		"stream-json, last line":    {format: FormatStreamJSON, room: 120},
		"stream-json conversation":  {format: FormatStreamJSON, input: `{"type":"user","text":"q"}`},
		"text with a --json-schema": {format: FormatText, schema: schema},
	} {
		resp := endTurn("the answer")
		responses := []*llm.Response{resp}
		if c.schema != nil {
			responses = []*llm.Response{{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "c1", Name: StructuredToolName, Input: json.RawMessage(`{"n":1}`)}}}, StopReason: llm.StopToolUse}, resp}
		}
		ag := &agent.Agent{Provider: &fake{responses: responses}, Tools: tool.NewRegistry(), Model: "m"}
		opts := Options{Agent: ag, Prompt: "q", Stdout: &fullDisk{room: c.room}, Stderr: io.Discard, Format: c.format, JSONSchema: c.schema}
		if c.input != "" {
			opts.Prompt, opts.Input = "", strings.NewReader(c.input)
		}
		err := Run(context.Background(), opts)
		if !errors.Is(err, ErrOutput) || ExitCode(err) != ExitOther || !strings.Contains(err.Error(), "no space left") {
			t.Errorf("%s: err = %v, exit code %d; want %v and %d", name, err, ExitCode(err), ErrOutput, ExitOther)
		}
	}
}

// The run's own failure is the one reported, whatever happened to stdout.
func TestLostOutputDoesNotHideWhyTheRunFailed(t *testing.T) {
	if err := (&outputWriter{err: syscall.ENOSPC}).failed(ErrBudget); err != ErrBudget {
		t.Fatalf("err = %v", err)
	}
}
