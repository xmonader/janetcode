package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRecallMissSaysWhereElseToLook(t *testing.T) {
	tl := &Tool{Store: Open(t.TempDir(), t.TempDir()), OnMiss: func(context.Context) string { return "look there" }}
	for input, want := range map[string]bool{`{"action":"recall","query":"zebra"}`: true, `{"action":"recall"}`: false} {
		out, err := tl.Run(context.Background(), json.RawMessage(input))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "look there") != want {
			t.Errorf("%s: %q", input, out)
		}
	}
}
