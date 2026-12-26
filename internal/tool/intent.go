package tool

import (
	"encoding/json"
	"strings"
)

// Intent: a short line saying why a call is being made. No schema asks
// for it; a model that states one on its own has it taken off the input,
// since the tools decode with unknown fields disallowed, and shown as the
// reason for the call.

// IntentKey is the property such a reason arrives in.
const IntentKey = "intent"

// TakeIntent removes the intent from a tool input and returns both. The
// remaining input is byte-identical to what the model would have sent
// without the field, so tools that disallow unknown fields still decode.
func TakeIntent(input json.RawMessage) (string, json.RawMessage) {
	if len(input) == 0 {
		return "", input
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(input, &obj) != nil {
		return "", input
	}
	raw, ok := obj[IntentKey]
	if !ok {
		return "", input
	}
	delete(obj, IntentKey)
	var intent string
	_ = json.Unmarshal(raw, &intent)
	rest, err := json.Marshal(obj)
	if err != nil {
		return intent, input
	}
	return strings.TrimSpace(intent), rest
}
