package shell

import (
	"reflect"
	"slices"
	"testing"
)

// A redirection's target was found by a pattern on the raw text, which a
// quoted > before it, a quote or a backslash inside it, or the <> operator
// led past the file really written.
func TestRedirectionTargetsAreReadAsTheShellPassesThem(t *testing.T) {
	posixOnly(t)
	t.Setenv("HOME", "/home/dev")
	t.Setenv("USERPROFILE", "/home/dev") // the home directory on Windows
	root := "/work/repo"
	for _, cmd := range []string{
		"echo x 1<>/home/dev/.bashrc",
		"echo x <>/home/dev/.bashrc",
		`echo x > \/home/dev/.bashrc`,
		`echo x > "."/../../home/dev/.bashrc`,
		`echo ">" >"/home/dev/.bashrc"`,
		`echo x > $'/home/dev/.bash\x72c'`,
		`echo x > /home/dev/'.bash'rc`,
		`echo x >& "/home/dev/.bashrc"`,
		`echo x > "$HOME"/.bashrc`,
	} {
		if risk, why := Classify(cmd, root); risk != RiskEscapes {
			t.Errorf("Classify(%q) = %v %q, want escapes", cmd, risk, why)
		}
		if got := WriteTargets(cmd, root); !slices.Contains(got, "/home/dev/.bashrc") {
			t.Errorf("WriteTargets(%q) = %q", cmd, got)
		}
	}
	for in, want := range map[string][]string{
		"a > x 2>> 'y z' &> w >| v >& u": {"x", "y z", "w", "v", "u"},
		"a 2>&1 >&2 2>&- < in <<< text":  nil,
		`a ">" '> b' \> c`:               nil,
		"a <<EOF > out":                  {"out"},
		"a 3<>both":                      {"both"},
	} {
		if got := Redirects(in); !reflect.DeepEqual(got, want) {
			t.Errorf("Redirects(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSafeReadsRedirectNowhere(t *testing.T) {
	posixOnly(t)
	for _, cmd := range []string{"echo hi 1<>pwned", "echo hi < . > /dev/stdin/pwned"} {
		if !writesPwned(t, cmd) {
			t.Logf("this bash does not write with %q", cmd)
		}
		if SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = true, but it writes a file", cmd)
		}
	}
	// bash dials for these names, and has no file behind them.
	for _, cmd := range []string{
		"cat < /dev/tcp/192.0.2.1/80",
		`cat < "/dev/udp/192.0.2.1/53"`,
		"echo x 1<>/dev/tcp/192.0.2.1/80",
		"cat < /dev/tcp/$USER.example.com/80",
		"cat < $(echo /dev/tcp/192.0.2.1/80)",
		"cat < ${x:-/dev/tcp/192.0.2.1/80}",
	} {
		if SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = true, but it opens a connection", cmd)
		}
	}
	for _, cmd := range []string{
		"wc -l < go.mod", "cat < $HOME/f", "cat <<< 'a > b'", "ls 2>&1", "ls 2>/dev/null", "ls > /dev/null 2>&1",
		"ls &>/dev/null", "echo x >/dev/stderr", "grep '>' f", `grep "a -> b" f`, "echo $((3 > 2))",
	} {
		if !SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = false", cmd)
		}
	}
}
