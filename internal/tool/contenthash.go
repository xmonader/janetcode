package tool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// ExpectedSHA256Key is the input field the agent adds when it applies the
// version of a file the user edited at an approval prompt. It holds the
// hash of the file's text as the prompt showed it, and the write refuses
// to go ahead on a file whose text has moved on since, so the user's
// whole-file version can never land on top of a change it did not see.
//
// It is internal: it is not in any tool's schema, and the agent strips it
// from what the model sends (see StripInternal), so only the agent's own
// replay of an approved edit can carry it.
const ExpectedSHA256Key = "expected_sha256"

// ContentHash is the hash a proposal records for the text it showed.
func ContentHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// StripInternal removes the agent-only fields from a call the model made.
// An input without any is returned byte for byte.
func StripInternal(input json.RawMessage) json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(input, &obj) != nil {
		return input
	}
	if _, ok := obj[ExpectedSHA256Key]; !ok {
		return input
	}
	delete(obj, ExpectedSHA256Key)
	out, err := json.Marshal(obj)
	if err != nil {
		return input
	}
	return out
}

// checkContentHash refuses a whole-file write whose precondition no
// longer holds: current is the file's text now (empty for a file that is
// not there), want the hash the user's version was made against.
func checkContentHash(want, current, display string) error {
	if want == ContentHash(current) {
		return nil
	}
	return NoChange(fmt.Errorf("%s changed while you were editing it; nothing was written", display))
}
