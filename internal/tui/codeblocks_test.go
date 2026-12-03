package tui

import (
	"reflect"
	"testing"
)

func TestCodeBlocks(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want []string
	}{
		{"none", "just prose, with `inline` code", nil},
		{"empty text", "", nil},
		{"language and bare", "a\n```go\nfunc f() {}\n```\nb\n```\nplain\n```\n", []string{"func f() {}", "plain"}},
		{"tildes", "~~~python\nprint(1)\n~~~", []string{"print(1)"}},
		{"longer fence holds a shorter one", "````md\nshow:\n```go\nx := 1\n```\n````", []string{"show:\n```go\nx := 1\n```"}},
		{"tildes hold backticks", "~~~\n```\nnot a fence here\n```\n~~~", []string{"```\nnot a fence here\n```"}},
		{"closing must match the character", "```\na\n~~~\nb\n```", []string{"a\n~~~\nb"}},
		{"a fence with text after does not close", "```\na\n``` not closed\nb\n```", []string{"a\n``` not closed\nb"}},
		{"inline triple backticks are not a fence", "use ```x``` here\n```\nreal\n```", []string{"real"}},
		{"indented in a list item", "1. run:\n   ```sh\n   go test ./...\n     -race\n   ```", []string{"go test ./...\n  -race"}},
		{"unclosed runs to the end", "```go\na\nb", []string{"a\nb"}},
		{"unclosed keeps no trailing newline", "```go\na\nb\n", []string{"a\nb"}},
		{"a deeply indented fence is content", "```python\ndef f():\n    \"\"\"\n    ```\n    x\n    ```\n    \"\"\"\n```\nafter", []string{"def f():\n    \"\"\"\n    ```\n    x\n    ```\n    \"\"\""}},
		{"closer slightly indented", "```\na\n  ```", []string{"a"}},
		{"empty block", "```\n```", []string{""}},
		{"crlf", "```\r\nx\r\n```\r\n", []string{"x"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := codeBlocks(c.md); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("codeBlocks(%q)\n got %q\nwant %q", c.md, got, c.want)
			}
		})
	}
}
