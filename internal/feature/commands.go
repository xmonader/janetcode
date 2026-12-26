package feature

import (
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/slash"
)

// commandWhen is the "when it helps" line for each built-in command.
var commandWhen = map[string]string{
	"/help":            "you want the keys, or what a feature is called: /help <topic> searches the catalogue and the manual",
	"/compact":         "the context gauge is high and you would rather summarise now than mid-task",
	"/compact-fast":    "the window is full and you want the cheap prune, not a paid summary",
	"/curator":         "an auto-generated skill has gone stale, or one you want to keep",
	"/recap":           "you come back to a session after a break and want to know where it stood, without spending a turn",
	"/import-claude":   "you used Claude Code before and want its MCP servers, permission rules, skills and agents here without retyping them",
	"/team":            "a task wants several agents with their own roles handing work to each other (a builder and a reviewer), or you want to watch, pause or stop the team that is running",
	"/personas":        "you hand work to subagents and want the same tone, output format or contract on every job without repeating it in each brief",
	"/clear":           "the next thing you want is unrelated to this conversation",
	"/resume":          "you want to pick up a session from yesterday, in this directory or any other",
	"/open":            "an error names a file and a line and you want to see it without leaving the session",
	"/diff":            "before committing, or to throw away one hunk the model wrote",
	"/share":           "a teammate should follow this session live in a browser and ask questions, without an account or any access beyond reading it (web UI)",
	"/fork":            "the conversation is worth keeping but you want to try a second direction from here (/fork stay lists the copy and stays)",
	"/add-dir":         "a sibling tree or generated directory the file tools should be allowed to touch",
	"/admit":           "you want a list, not just a directory, of the files the model may change (/admit mode explicit)",
	"/attach":          "the model should have a file as context that it must not edit",
	"/btw":             "a question about the current work that should not become a turn in the log",
	"/side":            "you want to go back and forth about something without it becoming part of this conversation",
	"/copy":            "you want the last reply on the clipboard without selecting it",
	"/config":          "you want to flip a catalogued setting without opening a picker",
	"/settings":        "you want to see every setting's current value and change several at once, without typing key=value for each",
	"/doctor":          "something is off and you want the same checkup janetcode --doctor prints, without changing files",
	"/title":           "a session you will want to find again by name",
	"/history":         "you remember what was said but not which session said it",
	"/find":            "the answer scrolled past and you want it back",
	"/stash":           "you want to send something else first without losing what you have typed",
	"/status":          "you are about to believe a success claim and want the checks behind it, with their statuses and whether the last edit outdated them",
	"/stats":           "you want to know where the turns, the tool calls and the money went",
	"/perf":            "a session felt slow and you want to know what was slow about it",
	"/undo":            "the model changed the wrong thing; this puts every file back as it was before the turn, or /undo about <description> reverts only the changes that match it",
	"/changes":         "you want to review what this session wrote, turn by turn, before trusting it",
	"/tour":            "a turn changed more than you will read line by line, and you want the risky hunks first and the churn out of the way",
	"/blame":           "a file looks wrong and you want to know which turn wrote which line",
	"/redo":            "the undo was the mistake",
	"/mcp":             "a project ships .mcp.json, or a remote server needs a login",
	"/cua":             "you want the model to operate the desktop through Cua Driver, not pixel clicks",
	"/hooks":           "the project ships .janetcode/hooks.json and you want to see or enable it",
	"/permissions":     "the same approval keeps coming up, or the project ships rules you want to trust",
	"/verify":          "you want the harness to run the build or the tests after every change and hand failures back to the model",
	"/lsp":             "an edit compiled in your head but the language server disagrees",
	"/jobs":            "a long command is running in the background and you want to watch its log or kill it",
	"/context":         "the gauge is filling and you want to know what is filling it before you compact",
	"/pause":           "you want to look at what a turn has done so far before it spends more, without losing it",
	"/queue":           "you typed several things while the model worked and want to change, drop or reorder them",
	"/todos":           "a long task is running and you want every step of the plan in a live overlay",
	"/inspect":         "something surprising happened and you want the state that produced it",
	"/reload":          "you just edited a skill, a rule or a memory entry and want the model to see it this turn",
	"/pin":             "a constraint the model keeps forgetting; a pin survives compaction",
	"/unpin":           "a pin has served its purpose and is now costing tokens every request",
	"/plan":            "a change big enough that you want to read the plan before any file is touched",
	"/accept":          "you want acceptance tests written and approved before any implementation, then locked so the model cannot edit its way to green",
	"/trajectory":      "you want the record of the session: every turn, step, tool call and compaction, with what each one took",
	"/feedback":        "you want to mark an answer good or bad for later review; it is not sent to the model",
	"/goal":            "a job that will take many turns and you would rather not press enter for each one",
	"/agents":          "a subagent is running or has finished and you want to watch it live, you want to hand a brief to a new one now, or /agents cancel <id> stops a running child",
	"/cd":              "the work has moved to another directory and you want the session to follow without losing the conversation",
	"/ssh":             "the files you want the model to edit live on another machine you can reach with ssh",
	"/docker":          "the files you want the model to edit live in a running container",
	"/readonly":        "you want answers about the code with no chance of it being changed",
	"/memory":          "you want to see, or correct, what janetcode has learned about this project",
	"/dream":           "auto-memory has piled up overlapping facts and you want them merged",
	"/flush":           "a long session established a lot (decisions, debugging routes, fixes) and you want it kept for a later /dream before the context is lost",
	"/sleep":           "a session just did something worth learning from and you want it consolidated into memory now, not at the next goal",
	"/init":            "a repository janetcode has never seen: this writes the JANETCODE.md it will read every session, from the languages, commands and layout the repository already shows",
	"/skills":          "you want to know which skill files the model can reach from here, what they cost every turn and which have earned it",
	"/rules":           "a path-scoped rule should have fired and you want to know why it did not",
	"/remember":        "a fact you are tired of repeating: it comes back in every future session here",
	"/forget":          "a remembered fact has gone stale or was wrong",
	"/yolo":            "a long batch of work you have already decided to trust",
	"/afk":             "you are stepping away and want the work to keep going: tools run without asking and questions get an assumption",
	"/auto":            "you trust in-workspace edits and read-only commands but still want to see the rest",
	"/routing":         "a route fires you do not trust, or a turn must stay on one model to the end",
	"/edits":           "you trust the file changes but still want to see every command before it runs",
	"/sandbox":         "you want bash isolated in a sandbox profile without retargeting file tools",
	"/review":          "you want two subagents to read the current diff before you commit",
	"/loop":            "a prompt you want repeated this session and restored when you resume it",
	"/settle":          "a finished session you want out of the way at the top of /resume",
	"/connect":         "first run, a new provider, or an API key that has changed",
	"/model":           "this task wants a cheaper, faster or stronger model than the last one, or one of the other slots (cheap, strong, advisor, vision) should be filled",
	"/features":        "you want to know what the harness is actually doing for this session -- which slot each job uses, whether the cascade, the forced advisor and the nudge are on -- and to change one without editing the config file",
	"/jev":             "the optional decision service needs turning on or off, pointing at a different pinned model, or explaining: what it costs and which consumers are asking",
	"/context-window":  "the model takes a bigger (or you want a smaller, cheaper) context than the default and compaction should run later (or sooner) this session",
	"/worktree":        "you want the agent on its own branch checkout so your tree stays untouched and the result is a branch to review",
	"/effort":          "this step is harder (or easier) than the last one and you want the same model to think harder (or answer sooner and cheaper) without switching models",
	"/usage":           "you want the tokens and the money for this session alone",
	"/budget":          "you want the session to stop on its own once it has spent a figure, instead of watching the cost line",
	"/export":          "you want the conversation as a file to paste into a review or an issue",
	"/theme":           "the current colours are hard to read, or you want a different look; try them live and keep the one you like",
	"/verbose":         "tool output is being folded and you want all of it for the whole transcript",
	"/vim":             "you edit prompts the way you edit code, with esc, dw and ciw",
	"/quit":            "you are done",
	"/why":             "the harness did something you did not ask for and you want it explained without spending a model call",
	"/hints":           "the one-time hints are in your way, or you want them back",
	"/eval":            "a session found or fixed something and you want it to stay caught: a regression test that replays it against this project",
	"/security-review": "a change touches input handling, auth, secrets or the network and you want it read by someone looking for attacks before you commit",
	"/commit":          "the session's work is done and should be committed on its own, without your unrelated edits or a stray .env riding along",
	"/pr":              "the branch is ready for review and you would rather not write the description or switch to the browser",
	"/proof":           "months later, or in code review now: which session and turn wrote a committed line, what actually showed it worked (mutation score included), and push/fetch to share notes since they are local until moved",
	"/recipe":          "a turn's tool calls worked and you would rather replay them for free next time than pay a model to redo the same steps",
	"/pr-comments":     "a reviewer left comments on the pull request and you want the model to address them",
	"/issue":           "the work starts from a GitHub issue and you want the model to read it",
	"/checkpoints":     "something went wrong a few turns back and you want to see what you can go back to, and how much of it a restore would cover",
	"/dryrun":          "you want to see the whole change — every file diff and every command — before any of it touches the disk",
	"/egress":          "you want to know which hosts the last turn sent data to, and which files and memories went with it",
	"/trust":           "a repository ships skills, hooks or MCP servers and you want to see what it would let in, or let it in",
	"/voice":           "typing is slow or painful for you, or a request is easier said than written",
	"/plugin":          "a set of commands, skills, agents, hooks or MCP servers someone packaged to install together",
	"/retry":           "a turn died on a provider error, or you cancelled it, and you want it run again without retyping the prompt",
	"/recover":         "janetcode was killed, crashed or lost its machine in the middle of a turn and you want that turn carried on rather than asked again",
}

// commandInvoke overrides what the catalogue says to type, for the few
// commands whose argument is not in the table. /help takes a topic but
// carries no args, so that enter on it in the command menu prints the
// sheet instead of waiting for one.
var commandInvoke = map[string]string{
	"/help": "/help [topic]",
}

// commandTopics adds search words for commands whose name does not
// contain the word a user would search for. It is deliberately short:
// the description already carries most of the vocabulary.
var commandTopics = map[string][]string{
	"/compact":         {"context", "full", "window", "summarise", "shrink", "long", "output", "forgot", "forget", "lost", "too long"},
	"/compact-fast":    {"context", "full", "window", "prune", "compress", "thinking", "cheap", "no summary"},
	"/curator":         {"skill", "skills", "archive", "pin", "auto", "learned"},
	"/recap":           {"summary", "summarize", "where", "was", "back", "break", "idle", "where was i", "catch me up", "what were we doing"},
	"/import-claude":   {"claude", "migrate", "import", "settings", "mcp", "skills"},
	"/team":            {"team", "agents", "handoff", "coordinator", "roles", "several agents", "group of agents", "reviewer", "together", "two agents", "three agents"},
	"/personas":        {"persona", "subagent", "tone", "overlay", "contract"},
	"/cua":             {"computer", "desktop", "driver", "accessibility", "screenshot", "click", "mcp"},
	"/context":         {"window", "full", "tokens", "gauge", "budget", "out of space", "running out", "too long", "memory full"},
	"/undo":            {"revert", "checkpoint", "snapshot", "mistake", "restore", "go back", "take back", "put back", "before", "wrong", "broke", "cancel the last", "roll back"},
	"/verify":          {"test", "tests", "build", "gate", "check", "ci", "lint"},
	"/remember":        {"memory", "persist", "across", "sessions", "learn", "recall", "forgot", "forget", "always do", "from now on", "keep in mind", "next time", "save this for"},
	"/memory":          {"remember", "persist", "across", "sessions", "learn", "recall", "forgot", "forget"},
	"/dream":           {"memory", "consolidate", "merge", "overlap", "learn"},
	"/flush":           {"memory", "capture", "inbox", "observations", "save", "session"},
	"/sleep":           {"memory", "consolidate", "learn", "session", "record", "ledger", "evidence"},
	"/resume":          {"session", "sessions", "continue", "yesterday", "reopen", "old conversation", "earlier conversation", "previous", "last time", "history", "chat", "yesterday's"},
	"/jobs":            {"background", "long", "running", "kill", "running commands", "still running"},
	"/agents":          {"subagent", "subagents", "overlay", "task", "continue", "team", "teammate", "swarm", "fork", "start", "cancel", "stop", "kill"},
	"/cd":              {"directory", "chdir", "move", "workspace", "root", "project"},
	"/ssh":             {"remote", "host", "workspace", "server", "run on a server", "another machine", "over ssh"},
	"/docker":          {"container", "remote", "workspace"},
	"/sandbox":         {"docker", "isolate", "container", "seatbelt", "landlock", "profile", "read-only", "strict", "isolated", "limit what commands"},
	"/review":          {"diff", "pr", "subagent", "bugs", "tests"},
	"/security-review": {"security", "vulnerability", "audit", "injection", "secrets", "diff"},
	"/loop":            {"cron", "repeat", "schedule", "interval", "every hour", "every day", "every minute", "again and again", "check every", "every 10 minutes"},
	"/auto":            {"approve", "safe", "mode"},
	"/permissions":     {"approve", "allow", "deny", "rule", "trust", "prompt", "stop asking", "asking", "always allow", "permission", "permissions", "stop bothering", "questions", "bothering"},
	"/pause":           {"hold", "wait", "resume", "stop", "suspend"},
	"/goal":            {"autonomous", "loop", "rounds", "keep", "going", "until it is done", "keep going", "keep working"},
	"/usage":           {"cost", "money", "price", "spend", "tokens", "budget", "how much", "bill", "spent", "cents", "dollars", "so far", "spending"},
	"/budget":          {"cost", "money", "spend", "ceiling", "limit", "max-cost", "stop at", "spending limit", "cap", "maximum", "cents", "dollars"},
	"/status":          {"verified", "checks", "evidence", "stale", "passed", "failed", "flaky", "tests", "is it tested", "did the tests pass", "tested"},
	"/stats":           {"cost", "money", "tokens", "turns", "counts", "how many", "totals"},
	"/perf":            {"slow", "time", "latency", "profile", "speed", "waiting", "taking forever", "forever", "takes long"},
	"/model":           {"switch", "provider", "cheaper", "faster", "stronger", "slot", "cheap", "strong", "advisor", "vision"},
	"/features":        {"toggle", "slot", "cascade", "escalate", "advisor", "nudge", "on", "off"},
	"/jev":             {"decisions", "jev", "typesafe", "triage", "intake", "outcome", "route"},
	"/context-window":  {"window", "context", "compaction", "tokens", "1m", "bigger", "limit"},
	"/worktree":        {"branch", "isolate", "checkout", "parallel", "sandbox", "separate copy", "working copy"},
	"/effort":          {"reasoning", "thinking", "harder", "budget", "tier", "max", "xhigh", "smarter", "faster"},
	"/why":             {"explain", "reason", "intervention", "harness", "did"},
	"/inspect":         {"state", "debug", "internals", "subject", "under the hood"},
	"/plan":            {"planning", "design", "approve", "before", "plan first", "before you start"},
	"/accept":          {"acceptance", "tdd", "test-first", "lock", "unlock", "approve", "gate", "tests", "tests first"},
	"/theme":           {"colour", "color", "palette", "dark", "light", "scheme", "contrast", "solarized", "gruvbox", "nord", "catppuccin", "dracula", "tokyo", "monokai", "kanagawa", "everforest", "matrix", "phosphor", "dark mode", "light mode", "colors", "colours", "change colors", "change colours"},
	"/add-dir":         {"directory", "root", "extra", "monorepo"},
	"/admit":           {"admission", "files", "allow", "explicit", "edit", "permit", "aider"},
	"/attach":          {"context", "read-only", "readonly", "file"},
	"/btw":             {"aside", "side", "question"},
	"/side":            {"aside", "tangent", "discussion", "discard", "branch"},
	"/copy":            {"clipboard", "paste"},
	"/config":          {"setting", "key"},
	"/settings":        {"setting", "config", "preferences", "options", "form", "turn off", "turn on", "change a setting"},
	"/doctor":          {"checkup", "health", "diagnose"},
	"/eval":            {"regression", "test", "keep", "replay", "task"},
	"/commit":          {"git", "commit", "message", "save", "stage", "save my work"},
	"/pr":              {"pull request", "github", "gh", "push", "review", "merge request", "a pr", "open a pr"},
	"/pr-comments":     {"pull request", "review", "comments", "github", "gh"},
	"/issue":           {"github", "issue", "ticket", "gh"},
	"/proof":           {"evidence", "commit", "notes", "attribution", "audit", "provenance"},
	"/recipe":          {"replay", "script", "automation", "macro", "save", "run", "no model", "tokens"},
	"/voice":           {"voice", "speech", "microphone", "dictate", "dictation", "speak", "talk", "accessibility"},
	"/retry":           {"retry", "again", "rerun", "failed", "error", "cancelled", "rate limit", "overloaded", "resend"},
	"/recover":         {"crash", "crashed", "killed", "interrupted", "resume", "recover", "died", "power", "durable"},
	"/trajectory":      {"trajectory", "timeline", "steps", "step by step", "history", "log", "record", "what you did", "what did you do", "what happened", "tool calls", "activity", "audit", "agent ran", "everything it did", "was doing"},
	"/lsp":             {"error", "errors", "diagnostics", "compile", "type error", "language server", "what errors", "warnings", "red", "squiggles"},
	"/redo":            {"redo", "undo the undo", "bring back"},
	"/checkpoints":     {"restore", "earlier version", "older version", "snapshot", "checkpoint", "go back", "history", "rewind", "roll back to"},
	"/dryrun":          {"preview", "dry run", "simulate", "pretend", "without making", "without changing", "what would"},
	"/blame":           {"who wrote", "blame", "author", "which change", "wrote", "who changed"},
	"/changes":         {"changes", "changed", "what changed", "modified", "edits", "files changed"},
	"/diff":            {"diff", "difference", "what changed", "compare", "changes"},
	"/tour":            {"walk me through", "walkthrough", "explain the changes", "review", "tour"},
	"/connect":         {"api key", "key", "login", "sign in", "provider", "account", "token"},
	"/yolo":            {"never ask", "everything", "without asking", "unattended"},
	"/readonly":        {"read only", "look only", "no changes", "don't change"},
	"/history":         {"search sessions", "old conversation", "past", "find a session"},
	"/export":          {"export", "markdown", "save the conversation", "transcript", "download"},
	"/find":            {"search the conversation", "find text", "search", "look for"},
	"/queue":           {"queue", "waiting messages", "next messages"},
	"/todos":           {"todo", "todos", "steps left", "progress", "checklist"},
	"/init":            {"instructions", "agents.md", "claude.md", "project rules", "set up"},
	"/help":            {"keys", "shortcuts", "what can you do", "commands"},
	"/quit":            {"exit", "close", "leave"},
	"/clear":           {"new conversation", "start over", "fresh", "reset", "new", "new chat", "start a new"},
	"/fork":            {"branch", "copy the conversation", "try another way"},
	"/skills":          {"skill", "skills"},
	"/mcp":             {"mcp", "tools", "integration", "connect a tool", "server"},
	"/hooks":           {"hook", "hooks", "after every edit", "run automatically"},
	"/plugin":          {"plugin", "plugins", "extension", "marketplace"},
	"/trust":           {"trust", "safe", "untrusted", "cloned"},
	"/egress":          {"privacy", "what was sent", "leaves my machine", "network", "sent"},
	"/open":            {"show a file", "view a file"},
	"/vim":             {"vim", "vi", "keybindings"},
	"/share":           {"share", "link", "teammate", "show someone", "colleague", "send this to"},
	"/rules":           {"rules"},
	"/pin":             {"pin", "always remember"},
	"/afk":             {"away", "lunch", "unattended", "while i am away", "while i'm away"},
}

// ByWord names the commands one word is a topic of: how a menu finds /lsp
// for someone who typed "/errors". Only whole topics count, so a word that
// merely occurs in a description offers nothing.
func ByWord(word string) []string {
	var out []string
	for _, c := range slash.Commands {
		for _, v := range stems(strings.ToLower(word)) {
			if len(v) >= 3 && slices.Contains(commandTopics[c.Name], v) {
				out = append(out, c.Name)
				break
			}
		}
	}
	return out
}

// Words are the one-word topics of a command, for a menu that searches in
// the browser.
func Words(name string) []string {
	var out []string
	for _, t := range commandTopics[name] {
		if !strings.Contains(t, " ") {
			out = append(out, t)
		}
	}
	return out
}

// Commands renders the slash command table as catalogue entries. It reads the
// tables and nothing else, so it is safe to call before a session exists
// (--inspect features does). TestEveryCommandIsCatalogued fails when a
// command has no When line.
func Commands() []Feature {
	out := make([]Feature, 0, len(slash.Commands))
	for _, c := range slash.Commands {
		invoke := c.Name
		switch {
		case commandInvoke[c.Name] != "":
			invoke = commandInvoke[c.Name]
		case c.Args != "":
			invoke += " " + c.Args
		}
		out = append(out, Feature{
			Name:   c.Name,
			Kind:   KindCommand,
			What:   firstClause(c.Help),
			When:   commandWhen[c.Name],
			Invoke: invoke,
			Topics: commandTopics[c.Name],
			Manual: "interface",
		})
	}
	return out
}

// firstClause keeps a command's description to one line. A few entries
// in the table explain two things separated by a semicolon; the
// catalogue wants the first, and the manual has the rest. The cut is
// Headline's, which will not break a line inside a bracket.
func firstClause(help string) string { return Headline(help, 31) }
