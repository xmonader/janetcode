package tool

import (
	"strings"
	"testing"
)

// recoverOrSame mirrors upstream normalizeEditStrings: unchanged on refusal.
func recoverOrSame(file, old, new string) (string, string) {
	if co, cn, ok := recoverUnicodeEscapes(file, old, new); ok {
		return co, cn
	}
	return old, new
}

func TestUnicodeRecoverySpelling(t *testing.T) {
	cases := []struct{ disk, old, next, want string }{
		{"你好", `\u4f60\u597d`, `\u518d\u89c1`, "再见"},
		{`\u4f60\u597d`, "你好", "再见", `\u518d\u89c1`},
		{`\u4F60\u597D`, "你好", "你们", `\u4F60\u4EEC`},
		{"😀", `\ud83d\ude00`, `\ud83d\ude01`, "😁"},
		{`\ud83d\ude00`, "😀", "😁", `\ud83d\ude01`},
	}
	for _, c := range cases {
		co, cn := recoverOrSame(c.disk, c.old, c.next)
		if co != c.disk || cn != c.want {
			t.Errorf("%q: got (%q,%q) want (%q,%q)", c.disk, co, cn, c.disk, c.want)
		}
	}
}

func TestUnicodeRecoveryRefusals(t *testing.T) {
	cases := []struct{ name, disk, old string }{
		{"mixed styles disk", "你好\n" + `\u4F60\u597D`, `\u4f60\u597d`},
		{"escaped vs literal ambiguous", `\u4f60\u597d` + "\n" + `\u4F60\u597D`, "你好"},
		{"half escaped", `\u4f60好`, "你好"},
		{"double backslash old", "你好", `\\u4f60\\u597d`},
		{"double backslash disk", `\\u4f60\\u597d`, "你好"},
		{"protected canonical", `\u4f60\u597d` + "\n" + `\\u4f60\u597d`, "你好"},
		{"overlap protected", `\\u4f60\u4f60\u4f60`, "你你"},
		{"splits tail", `\u4f60\u597d\u518d`, `你好\`},
		{"splits head", `\u4f60\u4f60`, "60你"},
		{"splits double backslash", "你好\\\\", `\u4f60\u597d` + `\`},
		{"short escape", "你好", `\u4f6\u597d`},
		{"brace escape", "你好", `\u{4f60}\u{597d}`},
		{"ascii only", "a\n", `\u0061\u000a`},
		{"different quote", `label = “你好”;`, `label = "\u4f60\u597d";`},
		{"x escape", `a\x41\u4f60\u597d`, "41你好"},
		{"x escape tail", `a\x41\u4f60\u597d`, "1你好"},
		{"brace in disk", `a\u{4f60}\u4f60\u597d`, "f60}你好"},
		{"brace in disk 2", `x\u{1F600}\u4f60`, "1F600}你"},
		{"brace in disk 3", `a\u{4f60}\u4f60\u597d`, "}你好"},
		{"regex escape", `/\s\u4f60\u597d/`, "s你好"},
		{"escape n", `a\n\u4f60\u597d`, "n你好"},
		{"trailing t", `\u4f60\u597d\t`, `你好\`},
		{"over budget", strings.Repeat(`\u4f60`, 4000), strings.Repeat("你", 4000)},
		{"unpaired surrogate", "你", `\ud800`},
	}
	for _, c := range cases {
		if co, cn, ok := recoverUnicodeEscapes(c.disk, c.old, "X"); ok {
			t.Errorf("%s: unexpected recovery (%q,%q)", c.name, co, cn)
		}
	}
}

func TestUnicodeRecoveryBackslashRuns(t *testing.T) {
	for _, n := range []int{2, 4, 10} {
		prefix := "C:" + strings.Repeat(`\`, n)
		co, cn, ok := recoverUnicodeEscapes(prefix+`share\u4f60\u597d`, "share你好", "client你好")
		if !ok || co != `share\u4f60\u597d` || cn != `client\u4f60\u597d` {
			t.Errorf("run %d: got (%q,%q,%v)", n, co, cn, ok)
		}
	}
	for _, esc := range []string{"n", "t", "r", "b", "f", "v", "0", `"`, "'", "/", `\`, "x", "s", "d", "w", "q"} {
		for _, c := range [][2]string{
			{`a\` + esc + `\u4f60\u597d`, esc + "你好"},
			{`\u4f60\u597d\` + esc, `你好\`},
		} {
			if _, _, ok := recoverUnicodeEscapes(c[0], c[1], "X"); ok {
				t.Errorf("escape %q in %q recovered", esc, c[0])
			}
		}
	}
}

func TestUnicodeRecoveryReplacementFusion(t *testing.T) {
	refuse := []struct{ disk, old, next string }{
		{`p = "\u4f60\u597d";`, "你好", `C:\路径`},
		{`{"a": "\u4f60\u597d\n"}`, "你好", `X\`},
		{`\u4f60\u597d`, "你", `C:\`},
		{`\u4f60;\u4f60\n`, "你", `X\`},
		{`{"a": "\u4f60"}`, "你", `C:\`},
		{`x = \u4f60north;`, "你", `X\`},
		{`\u4f60test`, "你", `X\`},
		{"你north", `\u4f60`, `X\`},
	}
	for _, c := range refuse {
		if _, _, ok := recoverUnicodeEscapes(c.disk, c.old, c.next); ok {
			t.Errorf("fusion in %q with %q recovered", c.disk, c.next)
		}
	}
	if _, cn, ok := recoverUnicodeEscapes(`\u4f60`, "你", `X\`); !ok || cn != `X\` {
		t.Errorf("trailing backslash at EOF: %q %v", cn, ok)
	}
	for _, c := range [][3]string{
		{`C:\\路径`, `C:\\` + `\u8def\u5f84`},
		{`X\\`, `X\\`},
		{`\n\t\u0022 $&`, `\n\t\u0022 $&`},
	} {
		co, cn, ok := recoverUnicodeEscapes(`\u4f60\u597d\n`, "你好", c[0])
		if !ok || co != `\u4f60\u597d` || cn != c[1] {
			t.Errorf("balanced %q: (%q,%q,%v)", c[0], co, cn, ok)
		}
	}
}

func TestUnicodeRecoveryTokens(t *testing.T) {
	for _, c := range [][2]string{{`\s`, `\d`}, {`\x41`, `\x42`}, {`\u{4f60}`, `\u{597d}`}} {
		disk := c[0] + `\u4f60\u597d`
		co, cn, ok := recoverUnicodeEscapes(disk, c[0]+"你好", c[1]+"再见")
		if !ok || co != disk || cn != c[1]+`\u518d\u89c1` {
			t.Errorf("%q: (%q,%q,%v)", c[0], co, cn, ok)
		}
	}
}

func TestUnicodeRecoveryBudget(t *testing.T) {
	for _, n := range []int{256, 257} {
		_, _, ok := recoverUnicodeEscapes(strings.Repeat(`\u4f60`, n), strings.Repeat("你", n), "好")
		if ok != (n == 256) {
			t.Errorf("n=%d ok=%v", n, ok)
		}
	}
}

func applyEdit(content, old, new string, all bool) (string, int, error) {
	out, n, _, err := oneEdit{Old: old, New: new, ReplaceAll: all}.apply(content, "f", 0, 1)
	return out, n, err
}

func TestUnicodeRecoveryApply(t *testing.T) {
	got, n, err := applyEdit("label = \"你好\";\n", `label = "\u4f60\u597d";`, `label = "\u518d\u89c1";`, false)
	if err != nil || n != 1 || got != "label = \"再见\";\n" {
		t.Fatalf("got %q n=%d err=%v", got, n, err)
	}
	got, _, err = applyEdit(`label = "\u4f60\u597d";`+"\n", `label = "你好";`, `label = "再见";`, false)
	if err != nil || got != `label = "\u518d\u89c1";`+"\n" {
		t.Fatalf("got %q err=%v", got, err)
	}
	// Exact match wins and new_string is not decoded.
	got, _, err = applyEdit(`\u4f60\u597d`+"\n你好\n", "你好", `\u518d\u89c1`, false)
	if err != nil || got != `\u4f60\u597d`+"\n"+`\u518d\u89c1`+"\n" {
		t.Fatalf("exact: %q err=%v", got, err)
	}
	// Mixed spellings: ambiguous, refused for both replace_all settings.
	mixed := "你好\n" + `\u4F60\u597D` + "\n"
	for _, all := range []bool{false, true} {
		if _, _, err := applyEdit(mixed, `\u4f60\u597d`, "再见", all); err == nil {
			t.Errorf("mixed replace_all=%v: expected error", all)
		}
	}
	// Identical candidates keep normal uniqueness rules.
	rep := "你好\n你好\n"
	if _, _, err := applyEdit(rep, `\u4f60\u597d`, `\u518d\u89c1`, false); err == nil {
		t.Error("repeated: expected multi-match error")
	}
	got, n, err = applyEdit(rep, `\u4f60\u597d`, `\u518d\u89c1`, true)
	if err != nil || n != 2 || got != "再见\n再见\n" {
		t.Errorf("replace_all: %q n=%d err=%v", got, n, err)
	}
	// Doubled backslashes and dollars survive in new_string.
	got, _, err = applyEdit("你好\n", `\u4f60\u597d`, `\u518d\u89c1 \\u4f60 \n \u0022 $& $$`, false)
	if err != nil || got != `再见 \\u4f60 \n \u0022 $& $$`+"\n" {
		t.Errorf("literal: %q err=%v", got, err)
	}
	// Protected canonical substrings.
	prot := `\u4f60\u597d` + "\n" + `\\u4f60\u597d` + "\n"
	if _, _, err := applyEdit(prot, "你好", "再见", true); err == nil {
		t.Error("protected: expected error")
	}
}
