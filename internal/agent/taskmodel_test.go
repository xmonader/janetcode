package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/persona"
	agentprofile "github.com/xmonader/janetcode/internal/skill/profile"
	"github.com/xmonader/janetcode/internal/tool"
)

func modelTask(t *testing.T, root string) (*Task, *scriptedByPrompt) {
	t.Helper()
	other := &scriptedByPrompt{}
	parent := &Agent{Provider: &scriptedByPrompt{}, Model: "session-model", System: "sys", AutoApprove: true}
	task := &Task{Parent: parent, Root: root, Models: func(name string) (llm.Provider, string, error) {
		if name != "fast one" {
			return nil, "", errors.New("no model matches " + name)
		}
		return other, "z-ai/glm-5.3-flash", nil
	}}
	parent.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, task)
	return task, other
}

func runTaskJSON(task *Task, in map[string]any) (string, error) {
	raw, _ := json.Marshal(in)
	return task.Run(context.Background(), raw)
}

// A profile's or persona's model that cannot be found is an error naming
// the file, never the session's model or the raw name, and nothing is
// checked out first.
func TestTaskProfileModelMustResolve(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha\n"), 0o644)
	gitInit(t, root)
	task, _ := modelTask(t, root)
	task.Profiles = func() []agentprofile.Profile {
		return []agentprofile.Profile{{Name: "rev", Model: "glm 9", Path: "/p/rev.md"}}
	}
	task.Personas = func() ([]persona.Persona, []string) {
		return []persona.Persona{{Name: "terse", Model: "glm 8", Instructions: "be terse"}}, nil
	}
	for want, in := range map[string]map[string]any{
		"/p/rev.md: model: no model matches glm 9":        {"prompt": "go", "agent": "rev", "edit": true},
		`config "personas"."terse": model: no model matc`: {"prompt": "go", "persona": "terse", "edit": true},
	} {
		if _, err := runTaskJSON(task, in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	out, err := exec.Command("git", "-C", root, "worktree", "list").Output()
	if err != nil || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
		t.Fatalf("a worktree was left: %s %v", out, err)
	}
	if ids := task.ChildIDs(); len(ids) != 0 {
		t.Fatal(ids)
	}
}

func TestTaskReportNamesTheModelThatRan(t *testing.T) {
	task, other := modelTask(t, t.TempDir())
	task.Profiles = func() []agentprofile.Profile {
		return []agentprofile.Profile{{Name: "rev", Model: "fast one"}, {Name: "same", Model: "inherit"}}
	}
	out, err := runTaskJSON(task, map[string]any{"prompt": "go", "agent": "rev"})
	if err != nil || !strings.Contains(out, "id=task-1 on z-ai/glm-5.3-flash:") {
		t.Fatalf("%q %v", out, err)
	}
	if other.calls == 0 {
		t.Fatal("the other provider was not called")
	}
	out, err = runTaskJSON(task, map[string]any{"prompt": "go", "agent": "same"})
	if err != nil || strings.Contains(out, "task-2 on ") {
		t.Fatalf("%q %v", out, err)
	}
	// A continued child keeps its model, and says so when asked for another.
	if _, err := runTaskJSON(task, map[string]any{"prompt": "again", "continue": "task-2", "model": "fast one"}); err == nil || !strings.Contains(err.Error(), "keeps its model") {
		t.Fatal(err)
	}
	if _, err := runTaskJSON(task, map[string]any{"prompt": "again", "continue": "task-1", "model": "fast one"}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskForkReportNamesItsModel(t *testing.T) {
	task, _ := modelTask(t, t.TempDir())
	if _, err := runTaskJSON(task, map[string]any{"prompt": "go", "fork": true, "model": "fast one"}); err != nil {
		t.Fatal(err)
	}
	if !task.Wait(context.Background()) {
		t.Fatal("fork did not end")
	}
	if got := strings.Join(task.FinishedForks(), "\n"); !strings.Contains(got, "id=task-1 on z-ai/glm-5.3-flash finished") {
		t.Fatal(got)
	}
}

func TestTaskModelParamAliases(t *testing.T) {
	param := func(aliases ...string) string {
		task := &Task{}
		if aliases != nil {
			task.Aliases = func() []string { return aliases }
		}
		var s struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(task.Schema(), &s); err != nil {
			t.Fatal(err)
		}
		return s.Properties["model"].Description
	}
	if d := param(); strings.Contains(d, "lias") || strings.Contains(d, "glm") || len(d) > modelParamMax {
		t.Fatal(len(d), d)
	}
	if d := param(`a"`); !strings.HasSuffix(d, `said: a".`) {
		t.Fatal(d)
	}
	d := param("fast", strings.Repeat("long", 20))
	if !strings.Contains(d, ` Aliases, only if said: fast.`) || len(d) > modelParamMax {
		t.Fatal(len(d), d)
	}
}
