package present

import "strings"

// A "!!command" is the user's own and stays theirs. Its call ID carries
// the fact, so both front ends can say so on the card for as long as the
// card exists, however it is redrawn.
const (
	PrivateShellPrefix = "shell-private-"
	NotShared          = "not shared with the model"
)

// PrivateShell reports the card of a "!!command".
func PrivateShell(callID string) bool { return strings.HasPrefix(callID, PrivateShellPrefix) }
