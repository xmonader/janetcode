package tool

import "regexp"

// serverOutput matches the line a server prints once it is up. It is the
// strong signal: a command that ran to its timeout while saying "Listening
// on :8000" was a server, whatever it was called.
var serverOutput = regexp.MustCompile(`(?i)\b(listening (on|at)|running on (https?://|\*|0\.0\.0\.0|127\.|localhost|\[::)|serving (http|on|at)|started server|server (started|running|is running|listening)|local:\s+https?://|ready (on|in) https?://|available on https?://)`)

// serverCommand matches the commands that start a server or a watcher.
// It is the weaker signal and only counts when the output has nothing
// better: a server that is slow to print its banner still runs forever.
var serverCommand = regexp.MustCompile(`(?i)(\brunserver\b|\buvicorn\b|\bgunicorn\b|\bflask\s+run\b|\bnpm\s+(run\s+)?(dev|start|serve|watch)\b|\byarn\s+(dev|start|serve|watch)\b|\bpnpm\s+(run\s+)?(dev|start|serve|watch)\b|\bhttp\.server\b|\bhttp-server\b|\bnext\s+dev\b|\bvite(\s|$)|--watch\b|\bnodemon\b|\bgo\s+run\b.*\bserve\b|\bcargo\s+watch\b|\bphp\s+-S\b|\brails\s+(s|server)\b)`)

// serverTimeoutHint is the line added to a timed-out foreground command
// that looks like a server. A server never exits, so waiting longer or
// retrying the same call times out again: the way out is to start it as a
// background job and carry on. Empty when the command does not look like
// one or jobs are not available, so a plain timeout reads as before.
func serverTimeoutHint(command, output string, background bool) string {
	if !background {
		return ""
	}
	if !serverOutput.MatchString(output) && !serverCommand.MatchString(command) {
		return ""
	}
	return "This looks like a server or watcher, which never exits on its own. Rerun it with bash background: true and use the job tool (output, wait, kill) to check on it, instead of running it in the foreground."
}
