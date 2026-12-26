package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// recorded writes a session of turns question/answer pairs.
func recorded(tb testing.TB, dir, cwd string, turns int, answer string) *Session {
	tb.Helper()
	s, err := New(dir, cwd, "p", "m")
	if err != nil {
		tb.Fatal(err)
	}
	for n := 1; n <= turns; n++ {
		for _, m := range []llm.Message{llm.TextMessage(llm.RoleUser, "question"), llm.TextMessage(llm.RoleAssistant, answer)} {
			m := m
			if _, err := s.Append(Event{Type: TypeUserMessage, Turn: n, Surface: true, Message: &m}); err != nil {
				tb.Fatal(err)
			}
		}
	}
	return s
}

func TestEachInProject(t *testing.T) {
	dir, cwd := t.TempDir(), t.TempDir()
	want := recorded(t, dir, cwd, 1, `The Flaky test: "quoted" café`)
	recorded(t, dir, t.TempDir(), 1, "flaky elsewhere")
	recorded(t, dir, cwd, 1, "nothing of note")
	live := recorded(t, dir, cwd, 1, "flaky right now")
	for _, words := range [][]string{{"flaky"}, {"flaky", `"quoted"`, "café"}} {
		var got []string
		err := EachInProject(context.Background(), dir, cwd, live.Meta.ID, words, func(s *Session) bool {
			got = append(got, s.Meta.ID)
			return true
		})
		if err != nil || len(got) != 1 || got[0] != want.Meta.ID {
			t.Errorf("%v: got %v, %v; want [%s]", words, got, err, want.Meta.ID)
		}
	}
}

func TestEachInProjectStops(t *testing.T) {
	dir, cwd := t.TempDir(), t.TempDir()
	for range 3 {
		recorded(t, dir, cwd, 1, "flaky")
	}
	ctx, cancel := context.WithCancel(context.Background())
	seen := 0
	err := EachInProject(ctx, dir, cwd, "", nil, func(*Session) bool { seen++; cancel(); return true })
	if !errors.Is(err, context.Canceled) || seen != 1 {
		t.Errorf("after cancel: %d sessions, %v", seen, err)
	}
	seen = 0
	if err := EachInProject(context.Background(), dir, cwd, "", nil, func(*Session) bool { seen++; return false }); err != nil || seen != 1 {
		t.Errorf("after false: %d sessions, %v", seen, err)
	}
}

// 500 sessions of this project, 200 of other projects, about 40 KB each.
// "miss" is the worst case that the byte check saves; "everywhere" is the
// worst it cannot: a word in every file that no message pairs up.
func BenchmarkEachInProject(b *testing.B) {
	dir, cwd, other := b.TempDir(), b.TempDir(), b.TempDir()
	body := strings.Repeat("the build passed after the change to the parser. ", 40)
	for i := range 700 {
		where := cwd
		if i%7 >= 5 {
			where = other
		}
		recorded(b, dir, where, 10, fmt.Sprintf("%s %d", body, i))
	}
	for name, word := range map[string]string{"miss": "flaky", "everywhere": "parser"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				if err := EachInProject(context.Background(), dir, cwd, "", []string{word}, func(*Session) bool { return true }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
