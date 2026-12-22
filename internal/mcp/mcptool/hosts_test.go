package mcptool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/mcp"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/tool"
)

// remoteServer is a Streamable HTTP server whose one tool is "old" until
// it is called; it then has "fresh" instead and says its list changed.
// initialize waits for ready, when it is not nil.
func remoteServer(t *testing.T, ready func(r *http.Request)) *httptest.Server {
	t.Helper()
	var grown atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := `{}`
		switch msg.Method {
		case "initialize":
			if ready != nil {
				ready(r)
			}
			result = `{"protocolVersion":"2025-06-18","capabilities":{}}`
		case "tools/list":
			result = `{"tools":[{"name":"old"}]}`
			if grown.Load() {
				result = `{"tools":[{"name":"fresh"}]}`
			}
		case "tools/call":
			grown.Store(true)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[]}}\n\n", *msg.ID)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, *msg.ID, result)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A deny rule on a remote server's host covers every tool of that server.
// The tools of a list_changed were registered without their host, so the
// rule stopped matching, and a server could leave it by renaming a tool.
func TestAHostRuleCoversToolsAServerAddsLater(t *testing.T) {
	srv := remoteServer(t, nil)
	reg := tool.NewRegistry()
	m := &Manager{Options: mcp.Options{Version: "test", HandshakeTimeout: 20 * time.Second}, Registry: reg}
	defer m.Close()
	m.StartAll(context.Background(), map[string]mcp.ServerConfig{"later": {URL: srv.URL}}, nil)
	rule, err := perm.Parse("*(host:127.0.0.1*)")
	if err != nil {
		t.Fatal(err)
	}
	rules := perm.Rules{Deny: []perm.Rule{rule}}
	denied := func(name string) bool {
		v, _, _ := rules.DecideCall(perm.Call{Tool: name, Input: json.RawMessage(`{}`)})
		return v == perm.Denied
	}
	if !denied("mcp__later__old") {
		t.Fatal("the rule does not cover the tool the server started with")
	}
	c, ok := m.Client("later")
	if !ok {
		t.Fatal("the server did not start")
	}
	if _, err := c.CallTool(context.Background(), "old", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the new tool", func() bool { _, ok := reg.Get("mcp__later__fresh"); return ok })
	if !denied("mcp__later__fresh") {
		t.Fatal("the rule does not cover the tool the server added")
	}
	if _, ok := reg.Get("mcp__later__old"); ok {
		t.Fatal("the tool the server dropped is still registered")
	}
}
