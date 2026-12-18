package secret

import (
	"strings"
	"testing"
)

func TestTableNumbersAndRestores(t *testing.T) {
	k1 := "ghp_" + strings.Repeat("aB3d", 9)
	k2 := "sk-ant-" + strings.Repeat("Zy9x", 8)
	tb := NewTable()
	out, n := tb.Redact("a=" + k1 + "\nb=" + k2 + "\nc=" + k1)
	if n != 3 || strings.Contains(out, k1) || strings.Contains(out, k2) {
		t.Fatalf("out=%q n=%d", out, n)
	}
	lines := strings.Split(out, "\n")
	if lines[0][2:] != lines[2][2:] || lines[0][2:] == lines[1][2:] || !strings.HasPrefix(lines[0], "a=[redacted:") {
		t.Fatalf("ids not stable per value: %q", out)
	}
	back, unknown := tb.Restore(out)
	if len(unknown) != 0 || back != "a="+k1+"\nb="+k2+"\nc="+k1 {
		t.Fatalf("restore = %q unknown=%v", back, unknown)
	}
}

func TestTableRestoreRefusesUnknown(t *testing.T) {
	tb := NewTable()
	for _, in := range []string{"x [redacted:7]", "x [redacted]", "[redacted:0]"} {
		out, unknown := tb.Restore(in)
		if len(unknown) != 1 || out != in {
			t.Fatalf("%q -> %q %v", in, out, unknown)
		}
	}
}

func TestPlainRedactUnchanged(t *testing.T) {
	out, _ := Redact("t=ghp_" + strings.Repeat("aB3d", 9))
	if out != "t="+Placeholder {
		t.Fatalf("out=%q", out)
	}
}
