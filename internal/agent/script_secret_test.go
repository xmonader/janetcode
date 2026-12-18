package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const scriptTestKey = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGH"

func TestScriptSecretRoundTrip(t *testing.T) {
	pythonOrSkip(t)
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "env.txt"), []byte("KEY="+scriptTestKey+"\n"), 0o644)
	_, s := scriptAgent(t, root)
	out := runScript(t, s, `
from janetcode_tools import read_file, write_file
t = read_file(path="env.txt")
print("SAW", t.strip())
write_file(path="copy.txt", content=t)
`)
	if strings.Contains(out, scriptTestKey) || !strings.Contains(out, "[redacted:1]") {
		t.Fatalf("script saw %q", out)
	}
	got, _ := os.ReadFile(filepath.Join(root, "copy.txt"))
	if !strings.Contains(string(got), scriptTestKey) {
		t.Fatalf("not restored: %q", got)
	}
}

func TestScriptUnknownPlaceholderRefused(t *testing.T) {
	pythonOrSkip(t)
	root := t.TempDir()
	_, s := scriptAgent(t, root)
	out := runScript(t, s, `
from janetcode_tools import write_file, ToolError
try:
    write_file(path="x.txt", content="K=[redacted:9]")
    print("WROTE")
except ToolError as e:
    print("REFUSED")
`)
	if !strings.Contains(out, "REFUSED") {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(root, "x.txt")); err == nil {
		t.Fatal("file written")
	}
}

func TestScriptScrubOffUnchanged(t *testing.T) {
	pythonOrSkip(t)
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "env.txt"), []byte("KEY="+scriptTestKey+"\n"), 0o644)
	ag, s := scriptAgent(t, root)
	ag.Off = map[string]bool{"scrub": true}
	out := runScript(t, s, `
from janetcode_tools import read_file
print(read_file(path="env.txt"))
`)
	if !strings.Contains(out, scriptTestKey) {
		t.Fatal(out)
	}
}
