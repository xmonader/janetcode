package mcptest

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
)

// LastWordBytes is how much text LastWordServer answers a call with: far
// more than a pipe holds, so part of the reply is still unread when the
// server exits.
const LastWordBytes = 1 << 20

// LastWordServer answers one tools/call and exits at once, as a server
// that crashes after its work, or one made for a single call, does.
func LastWordServer() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<16), 16<<20)
	send := func(id, result any) {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		os.Stdout.Write(append(b, '\n'))
	}
	for in.Scan() {
		var msg fakeMessage
		if err := json.Unmarshal(in.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			send(msg.ID, map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "lastword", "version": "0.1"},
			})
		case "tools/list":
			send(msg.ID, map[string]any{"tools": []map[string]any{{"name": "answer", "inputSchema": map[string]any{"type": "object"}}}})
		case "tools/call":
			send(msg.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": strings.Repeat("x", LastWordBytes)}}})
			os.Exit(0)
		}
	}
}
