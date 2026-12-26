package feature

import (
	"slices"
	"testing"
)

// People describe what they want; they do not know what it is called. Each
// phrase finds its command among the first three.
func TestPlainWordsFindTheCommand(t *testing.T) {
	c := New()
	c.AddAll(Commands())
	for _, p := range [][2]string{
		{"show me what you did step by step", "/trajectory"},
		{"see every tool call of the session", "/trajectory"},
		{"what happened in this session", "/trajectory"},
		{"what errors are in this file", "/lsp"},
		{"compile errors", "/lsp"},
		{"type errors", "/lsp"},
		{"errors", "/lsp"},
		{"go back to before", "/undo"},
		{"revert", "/undo"},
		{"restore an earlier version", "/checkpoints"},
		{"how much did this cost", "/usage"},
		{"money", "/usage"},
		{"stop at 50 cents", "/budget"},
		{"spending limit", "/budget"},
		{"why did you do that", "/why"},
		{"who wrote this line", "/blame"},
		{"preview changes without making them", "/dryrun"},
		{"use another model", "/model"},
		{"cheaper model", "/model"},
		{"api key", "/connect"},
		{"stop asking me", "/permissions"},
		{"open an old conversation", "/resume"},
		{"save the conversation to a file", "/export"},
		{"dark mode", "/theme"},
		{"colours", "/theme"},
		{"run on a server", "/ssh"},
		{"container", "/docker"},
		{"tests before code", "/accept"},
		{"repeat this every hour", "/loop"},
		{"why is it slow", "/perf"},
		{"running commands", "/jobs"},
		{"github issue", "/issue"},
		{"pull request", "/pr"},
		{"several agents", "/team"},
		{"speak instead of typing", "/voice"},
		{"is it tested", "/status"},
		{"search the conversation", "/find"},
		{"out of space", "/context"},
		{"list everything the agent ran", "/trajectory"},
		{"let me see the timeline", "/trajectory"},
		{"replay what it was doing", "/trajectory"},
		{"does the code have any diagnostics", "/lsp"},
		{"is there a compile error", "/lsp"},
		{"cancel the last change", "/undo"},
		{"you broke it, put it back", "/undo"},
		{"roll back to this morning", "/checkpoints"},
		{"am I spending too much", "/usage"},
		{"tokens so far", "/usage"},
		{"dont spend more than 1 dollar", "/budget"},
		{"explain your decision", "/why"},
		{"who changed this function", "/blame"},
		{"just show me what would change", "/dryrun"},
		{"switch to gpt", "/model"},
		{"change my api key", "/connect"},
		{"stop bothering me with questions", "/permissions"},
		{"go to yesterday's chat", "/resume"},
		{"download the chat", "/export"},
		{"change colors", "/theme"},
		{"work on a remote machine", "/ssh"},
		{"check every 10 minutes", "/loop"},
		{"it is taking forever", "/perf"},
		{"what is running in the background", "/jobs"},
		{"make a PR", "/pr"},
		{"two agents one writes one reviews", "/team"},
		{"use my microphone", "/voice"},
		{"start a new chat", "/clear"},
		{"make it think harder", "/effort"},
		{"add a tool", "/mcp"},
		{"forget what I told you", "/forget"},
		{"tell me what files changed", "/changes"},
		{"keyboard shortcuts", "/help"},
		{"find a word in this chat", "/find"},
		{"save this for next time", "/remember"},
		{"read only mode", "/readonly"},
		{"write the tests first", "/accept"},
		{"let it run while I am away", "/afk"},
		{"send this to a colleague", "/share"},
		{"the conversation is too long", "/compact"},
	} {
		if got := names(c.Find(p[0], 3)); !slices.Contains(got, p[1]) {
			t.Errorf("%q finds %v, not %s", p[0], got, p[1])
		}
	}
}

func TestByWord(t *testing.T) {
	for word, want := range map[string]string{"errors": "/lsp", "error": "/lsp", "steps": "/trajectory", "money": "/usage", "revert": "/undo", "Privacy": "/egress"} {
		if got := ByWord(word); !slices.Contains(got, want) {
			t.Errorf("%s = %v, want %s in it", word, got, want)
		}
	}
	// A word in some description is not what a command is about.
	if got := ByWord("zzz"); got != nil {
		t.Errorf("zzz = %v", got)
	}
}
