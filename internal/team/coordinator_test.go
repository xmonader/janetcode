package team

import (
	"context"
	"strings"
	"testing"
)

const led = `---
coordinator: maya
---
## maya
Leads.
## bo
edit: yes
Builds.
## cy
Reviews.
## di
Also reviews.
`

// assign is a coordinator turn that assigns each pair, to and message.
func assign(refused *[]string, pairs ...string) act {
	return func(_ context.Context, turn Turn) (Reply, error) {
		for i := 0; i < len(pairs); i += 2 {
			if _, err := turn.Calls.Assign(pairs[i], pairs[i+1]); err != nil && refused != nil {
				*refused = append(*refused, err.Error())
			}
		}
		return Reply{Text: "assigned"}, nil
	}
}

func finish(report string) act {
	return func(_ context.Context, turn Turn) (Reply, error) {
		_, err := turn.Calls.Finish(report)
		return Reply{Text: "bye"}, err
	}
}

func TestCoordinatorAssignsUntilItFinishes(t *testing.T) {
	var refused []string
	started, release := make(chan string), make(chan struct{})
	e, f := newFake(t, led, map[string][]act{
		"maya": {assign(&refused, "bo", "build it", "cy", "review", "zed", "x"), assign(&refused, "cy", "review", "di", "review", "bo", "more"), finish("all good")},
		"cy":   {hold(started, release, say("c"))},
		"di":   {hold(started, release, say("d"))},
	}, nil)
	done := start(e)
	<-started // both at once
	<-started
	close(release)
	s := <-done
	if s.State != Finished || s.Report != "all good" || s.Rounds != 2 {
		t.Fatalf("status = %+v", s)
	}
	if len(refused) != 3 {
		t.Fatalf("refused = %q", refused)
	}
	want(t, refused[0], "an editor cannot work beside readers")
	want(t, refused[1], `no member is called "zed"`)
	want(t, refused[2], "moving tree")
	want(t, f.input("maya", 0), "- bo (edits, waiting): Builds.")
	want(t, f.input("bo", 0), "the coordinator, who assigns you this")
	want(t, f.input("bo", 0), "build it")
	want(t, f.input("maya", 1), "report of bo")
	if n := strings.Count(f.ran(), "bo"); n != 1 {
		t.Errorf("a refused assignment ran: %s", f.ran())
	}
}

func TestTwoEditorsAreNeverAssignedTogether(t *testing.T) {
	var refused []string
	const file = "---\ncoordinator: m\n---\n## m\nx\n## a\nedit: yes\ny\n## b\nedit: yes\nz\n"
	e, _ := newFake(t, file, map[string][]act{"m": {assign(&refused, "a", "1", "b", "2"), finish("ok")}}, nil)
	e.Run(context.Background())
	if len(refused) != 1 || !strings.Contains(refused[0], "only one editor") {
		t.Fatalf("refused = %q", refused)
	}
}

func TestCoordinatorThatDoesNeither(t *testing.T) {
	e, f := newFake(t, led, map[string][]act{"maya": {say("hmm"), say("I think it is done")}}, nil)
	s := e.Run(context.Background())
	if s.State != Finished || !strings.Contains(s.Outcome, "never called finish") || !strings.Contains(s.Report, "I think it is done") {
		t.Fatalf("status = %+v", s)
	}
	want(t, f.input("maya", 1), "without calling assign or finish")
}

func TestCoordinatorRoundLimit(t *testing.T) {
	var refused []string
	file := strings.Replace(led, "coordinator: maya", "coordinator: maya\nmax_rounds: 1", 1)
	e, f := newFake(t, file, map[string][]act{"maya": {assign(&refused, "cy", "1"), assign(&refused, "cy", "2")}}, nil)
	s := e.Run(context.Background())
	if s.State != Stopped || !strings.Contains(s.Outcome, "round limit of 1") || f.ran() != "maya cy maya" {
		t.Fatalf("status = %+v, ran %s", s, f.ran())
	}
	want(t, f.input("maya", 1), "This is your last turn")
	want(t, refused[0], "call finish")
}

func TestCoordinatorThatFailsTwicePauses(t *testing.T) {
	e, f := newFake(t, led, map[string][]act{"maya": {boom, boom, finish("ok")}}, nil)
	done := start(e)
	f.until("team paused: maya")
	if err := e.Resume(); err != nil {
		t.Fatal(err)
	}
	if s := <-done; s.State != Finished || s.Report != "ok" {
		t.Fatalf("status = %+v", s)
	}
}

func TestPauseAndStopDuringAnAssignment(t *testing.T) {
	started, release := make(chan string), make(chan struct{})
	e, f := newFake(t, led, map[string][]act{
		"maya": {assign(nil, "cy", "go")},
		"cy":   {hold(started, release, say("c"))},
	}, nil)
	done := start(e)
	<-started
	if err := e.Pause(); err != nil {
		t.Fatal(err)
	}
	close(release)
	f.until("cy is done")
	if s := e.Status(); s.State != Paused || f.ran() != "maya cy" {
		t.Fatalf("status = %+v, ran %s", s, f.ran())
	}
	if err := e.Stop(); err != nil {
		t.Fatal(err)
	}
	if s := <-done; s.State != Stopped || f.ran() != "maya cy" {
		t.Fatalf("status = %+v, ran %s", s, f.ran())
	}
}

func TestTheCoordinatorCannotBeDismissedAndMembersReportOnly(t *testing.T) {
	var refusal error
	e, f := newFake(t, led, map[string][]act{
		"maya": {assign(nil, "cy", "go"), finish("ok")},
		"cy": {func(_ context.Context, turn Turn) (Reply, error) {
			_, refusal = turn.Calls.HandOff("bo", "fix", "back")
			if _, err := turn.Calls.Assign("di", "x"); err == nil {
				t.Error("a member assigned work")
			}
			if _, err := turn.Calls.Finish("x"); err == nil {
				t.Error("a member finished the team")
			}
			_, err := turn.Calls.HandOff("", "stuck on the schema", "blocked")
			return Reply{Text: "x"}, err
		}},
	}, nil)
	if err := e.Dismiss("maya", true); err == nil || !strings.Contains(err.Error(), "coordinator") {
		t.Fatalf("err = %v", err)
	}
	e.Run(context.Background())
	if refusal == nil {
		t.Error("a member sent work back past its coordinator")
	}
	want(t, f.input("maya", 1), "(blocked) stuck on the schema")
}
