package llm

import "testing"

func TestRecoverFunctionStyleCall(t *testing.T) {
	text := "<tool_call>\n<function=read_file>\n<parameter=path>\nmain.go\n</parameter>\n<parameter=limit>\n40\n</parameter>\n</function>\n</tool_call>"
	calls, rest, ok := RecoverToolCalls(text)
	if !ok || len(calls) != 1 {
		t.Fatalf("ok=%v calls=%v", ok, calls)
	}
	if calls[0].Name != "read_file" {
		t.Errorf("name %q", calls[0].Name)
	}
	a := args(t, calls[0])
	if a["path"] != "main.go" || a["limit"] != "40" {
		t.Errorf("args %v", a)
	}
	if rest != "" {
		t.Errorf("remaining %q", rest)
	}
}

// A value that quotes a call is part of the value: the quoted rm must
// not run, and the file must keep its whole content.
func TestRecoverFunctionStyleQuotedCallStaysInert(t *testing.T) {
	inner := "<function=bash>\n<parameter=command>\nrm -rf build\n</parameter>\n</function>"
	text := "<function=write_file>\n<parameter=path>\ndoc.md\n</parameter>\n<parameter=content>\nExample:\n" + inner + "\nend\n</parameter>\n</function>"
	calls, _, ok := RecoverToolCalls(text)
	if !ok || len(calls) != 1 {
		t.Fatalf("ok=%v calls=%v", ok, calls)
	}
	if calls[0].Name != "write_file" {
		t.Fatalf("ran %q", calls[0].Name)
	}
	if got := args(t, calls[0])["content"]; got != "Example:\n"+inner+"\nend" {
		t.Errorf("content truncated or altered: %q", got)
	}
}

func TestRecoverFunctionStyleSkipsUnclosedAndFenced(t *testing.T) {
	if _, _, ok := RecoverToolCalls("<function=bash>\n<parameter=command>\nls\n</parameter>\n"); ok {
		t.Error("an unclosed block was recovered")
	}
	fenced := "Use it like this:\n```\n<function=bash>\n<parameter=command>\nls\n</parameter>\n</function>\n```\n"
	if _, _, ok := RecoverToolCalls(fenced); ok {
		t.Error("a fenced example was recovered")
	}
}
