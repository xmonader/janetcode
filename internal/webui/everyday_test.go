package webui

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/slash"
)

// The page's "/" menu reads /api/commands: the everyday commands this
// front-end implements come first, in slash.Everyday's order, ranked and
// described, so the menu has no list of its own.
func TestCommandsAPILeadsWithEveryday(t *testing.T) {
	rec := httptest.NewRecorder()
	(&server{}).commandsAPI(rec, httptest.NewRequest("GET", "/api/commands", nil))
	var got []slash.Command
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, e := range slash.Everyday {
		if webDispatch[e.Name] != nil {
			want = append(want, e.Name)
		}
	}
	if len(got) != len(webCommands) || len(want) == 0 {
		t.Fatalf("%d commands, %d everyday", len(got), len(want))
	}
	for i, c := range got {
		if i < len(want) {
			if c.Name != want[i] || c.Rank == 0 || c.Short == "" {
				t.Errorf("command %d = %+v, want %s", i, c, want[i])
			}
		} else if c.Rank != 0 {
			t.Errorf("everyday %s is at %d, after a rare one", c.Name, i)
		}
	}
}

// /help lists the everyday commands; /help all lists every one.
func TestWebHelpEverydayAndAll(t *testing.T) {
	s := &server{}
	s.help("")
	brief := s.sheetText(t)
	if !strings.Contains(brief, "/model ") || strings.Contains(brief, "/trajectory") || !strings.Contains(brief, "/help all") {
		t.Errorf("/help:\n%s", brief)
	}
	s.help("all")
	all := s.sheetText(t)
	for _, name := range webCommands {
		if !strings.Contains(all, name+" ") {
			t.Errorf("/help all lacks %s", name)
		}
	}
}
