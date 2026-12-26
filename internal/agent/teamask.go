package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/team"
)

// AskedBy says what the user themselves wrote for the next turn, which a
// front-end knows and a turn's blocks do not: they also carry attached
// files, hook output and the harness's own prompts. What the message
// quotes is left out.
func (a *Agent) AskedBy(words string) {
	// A background run carries piped input in its prompt.
	words, _, _ = strings.Cut(words, "\n\n<stdin>\n")
	words = strings.TrimSpace(prompt.OwnWords(words))
	a.approver.mu.Lock()
	a.asked = words
	a.approver.mu.Unlock()
}

// withTeamNote points the model at the team tool when the user's own words
// ask for a team. The tool is deferred and only named in tool_search's
// list, which a model asked for a team does not think to open. The note
// joins that message and nothing before it, so the cached prefix stays.
func (a *Agent) withTeamNote(blocks []llm.Block) []llm.Block {
	a.approver.mu.Lock()
	words := a.asked
	a.asked, a.askedTeam = "", ""
	a.approver.mu.Unlock()
	if words == "" || a.forSubagent || a.Forked || a.Tools == nil {
		return blocks
	}
	task := a.TaskTool()
	if task == nil {
		return blocks
	}
	var saved []string
	for _, f := range task.teamFiles() {
		saved = append(saved, f.Name)
	}
	name, people, asked := team.Asked(words, saved)
	if !asked {
		return blocks
	}
	a.approver.mu.Lock()
	a.askedTeam = words
	a.approver.mu.Unlock()
	if _, search := a.Tools.Get("tool_search"); !search || task.liveTeam() != nil || a.Tools.Loaded("team") {
		return blocks
	}
	if _, refused := a.Tools.Withheld("team"); refused || !slices.Contains(a.Tools.Loadable(), "team") {
		return blocks
	}
	note := `[If the user is asking here for several agents to work on this, load the team tool with tool_search {"query":"team"} and start them with it, instead of task or doing the work yourself. If not, ignore this note.]`
	if len(people) > 0 {
		note = fmt.Sprintf(`[The user gives %s jobs of their own. Unless those are parts of the program or people in it, they are agents to run: load the team tool with tool_search {"query":"team"} and start them as members, instead of doing their work yourself.]`, strings.Join(people, ", "))
	}
	if name != "" {
		note = fmt.Sprintf(`[If the user is asking here for the saved team %q, load the team tool with tool_search {"query":"team"} and start it with {"team":%q,"task":...}. If not, ignore this note.]`, name, name)
	}
	return append(blocks[:len(blocks):len(blocks)], llm.Block{Type: llm.BlockText, Text: note, Synthetic: true})
}

// askedForTeam is what the user wrote, when this turn's message of theirs
// asks for a team: the job to give one that was started without saying it.
func (a *Agent) askedForTeam() string {
	a.approver.mu.Lock()
	defer a.approver.mu.Unlock()
	return a.askedTeam
}
