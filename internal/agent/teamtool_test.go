package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/team"
)

func TestTeamToolRunsADescribedTeamAndSaveWritesIt(t *testing.T) {
	parent, task, _ := teamSession(t, &teamProvider{})
	cfg := t.TempDir()
	task.TeamDir, task.TeamForeground = cfg, true
	task.Teams = func() []team.File { return team.Load("", cfg) }
	tl := &TeamTool{Task: task}
	run := func(input string) (string, error) { return tl.Run(context.Background(), json.RawMessage(input)) }

	if res := parent.TeamCommand(context.Background(), "save pair"); !strings.Contains(res.Error, "no team has been described") {
		t.Errorf("save with nothing to save: %+v", res)
	}
	// Members sent as a string of JSON, as models do.
	out, err := run(`{"task":"go","members":"[{\"name\":\"ada\",\"does\":\"Looks.\"},{\"name\":\"rex\",\"does\":\"Checks.\"}]"}`)
	if err != nil || !strings.Contains(out, `team "adhoc" finished`) || !strings.Contains(out, "done by rex") {
		t.Fatalf("run: %q %v", out, err)
	}
	for input, want := range map[string]string{
		`{"task":"go","members":[{"name":"a","does":"x","tools":"all"}]}`: "unknown field",
		`{"task":"go","team":"nobody"}`:                                   `no team is called "nobody"`,
		`{"task":"go"}`:                                                   "give task with team or members",
		`{"action":"stop","task":"go"}`:                                   "either an action",
		`{"action":"pause"}`:                                              "has ended",
		`{"action":"nap"}`:                                                "unknown action",
		`{"task":"go","members":[{"name":"a","does":"x","edit":true},{"name":"b","does":"y"}],"flow":"a & b"}`: "step of its own",
	} {
		if _, err := run(input); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", input, err, want)
		}
	}
	if res := parent.TeamCommand(context.Background(), "save ../pair"); res.Error == "" {
		t.Error("saved outside the config directory")
	}
	if res := parent.TeamCommand(context.Background(), "save pair"); res.Error != "" {
		t.Fatalf("save: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(cfg, "teams", "pair.md")); err != nil {
		t.Fatal(err)
	}
	if res := parent.TeamCommand(context.Background(), ""); !strings.Contains(res.Sheet, "pair (user): ada, rex") {
		t.Errorf("list: %q", res.Sheet)
	}
	if res := parent.TeamCommand(context.Background(), "show pair"); !strings.Contains(res.Sheet, "## ada") {
		t.Errorf("show: %+v", res)
	}
	if res := parent.TeamCommand(context.Background(), "status"); !strings.Contains(res.Sheet, "team adhoc: finished") || !strings.Contains(res.Sheet, "done by rex") {
		t.Errorf("status: %q", res.Sheet)
	}
}

func TestTeamCommandRunsInTheBackgroundAndWakesAnEditor(t *testing.T) {
	prov := &teamProvider{script: map[string][]func(llm.Request) *llm.Response{
		"ada": {words("first"), callTool("write_file", `{"path":"late.txt","content":"l\n"}`), words("woke")},
	}}
	parent, task, _ := teamSession(t, prov)
	cfg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cfg, "teams"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "teams", "one.md"), []byte("## ada\nedit: yes\nBuilds.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	task.Teams = func() []team.File { return team.Load("", cfg) }
	task.SetTeamNotice(func(string) {})
	if res := parent.TeamCommand(context.Background(), "run one do it"); res.Error != "" {
		t.Fatalf("run: %+v", res)
	}
	task.running.Wait()
	if n := parent.FinishedForks(); len(n) != 1 || !strings.Contains(n[0], "first") {
		t.Fatalf("reports = %q", n)
	}
	res := parent.TeamCommand(context.Background(), "message ada add a file")
	if res.Error != "" || !strings.Contains(strings.Join(res.Notes, ""), "was woken") {
		t.Fatalf("message: %+v", res)
	}
	task.running.Wait()
	if n := parent.FinishedForks(); len(n) != 1 || !strings.Contains(n[0], "late.txt") || !strings.Contains(n[0], "Patch saved to") {
		t.Fatalf("after waking = %q", n)
	}
}
