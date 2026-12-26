package present

import (
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/secret"
)

// A "!!command" is the user's own and stays theirs. Its call ID carries
// the fact, so both front ends can say so on the card for as long as the
// card exists, however it is redrawn.
const (
	PrivateShellPrefix = "shell-private-"
	NotShared          = "not shared with the model"
)

// PrivateShell reports the card of a "!!command".
func PrivateShell(callID string) bool { return strings.HasPrefix(callID, PrivateShellPrefix) }

// ShellOutput is what a finished "!command" shows and shares: its output
// with credentials taken out, as for a command the model runs, and a note
// saying so, or "". A "!!command" keeps its output whole: the model never
// gets it, and it is how to look at the real value.
func ShellOutput(callID, out string) (shown, note string) {
	if PrivateShell(callID) {
		return out, ""
	}
	shown, n := secret.Redact(out)
	switch n {
	case 0:
		return out, ""
	case 1:
		return shown, "1 credential hidden, !! shows it to you only"
	}
	return shown, fmt.Sprintf("%d credentials hidden, !! shows them to you only", n)
}
