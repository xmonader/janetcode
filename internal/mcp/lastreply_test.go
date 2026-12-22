package mcp

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/xmonader/janetcode/internal/mcp/mcptest"
)

// A server that answers a call and exits had its reply cut off: reaping
// the process closed the pipe the reply was still being read from. The
// call then failed as a lost connection although the tool had run and
// said so.
func TestTheLastReplyOfAServerThatExitsIsDelivered(t *testing.T) {
	for i := range 5 {
		c, err := Start(context.Background(), "s", ServerConfig{Command: os.Args[0], Env: map[string]string{"MCP_FAKE_SERVER": "lastword"}}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		res, err := c.CallTool(context.Background(), "answer", nil)
		c.Close()
		if err != nil || len(res.Text) != mcptest.LastWordBytes {
			t.Fatalf("call %d: %d bytes, err = %v", i, len(res.Text), err)
		}
	}
}

// replyThenGone answers every request and loses the connection before the
// caller gets to look.
type replyThenGone struct{ c *Client }

func (r replyThenGone) send(_ context.Context, msg rpcMessage) error {
	r.c.dispatch(rpcMessage{ID: msg.ID, Result: json.RawMessage(`{}`)})
	r.c.exited(nil)
	return nil
}
func (replyThenGone) close()       {}
func (replyThenGone) hint() string { return "" }

// With the reply in hand and the connection over, both cases of the
// caller's select are ready and Go picks one at random; the reply has to
// win every time.
func TestAReplyInHandBeatsTheDisconnect(t *testing.T) {
	for i := range 100 {
		c, _ := newStubClient()
		c.tr = replyThenGone{c}
		if _, err := c.call(context.Background(), "tools/call", nil); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
}
