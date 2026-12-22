package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// writesPwned runs a line with bash in an empty directory and reports
// whether it left a file called pwned there. The lines tests pass here do
// nothing else.
func writesPwned(t *testing.T, line string) bool {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("b\na\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, "-o", "pipefail", "-c", line)
	cmd.Dir = dir
	_, _ = cmd.CombinedOutput() // the file is the answer, not the status
	_, err = os.Stat(filepath.Join(dir, "pwned"))
	return err == nil
}

// The apostrophe in a comment opened a string that ran to the end of the
// text, so every line after `# don't` was taken for quoted text: AUTO mode
// ran it unasked and the catastrophic patterns never saw it.
func TestCommentsDoNotHideTheLinesAfterThem(t *testing.T) {
	posixOnly(t)
	root := "/work/repo"
	for _, cmd := range []string{
		"ls # don't recurse\ntouch pwned",
		"ls # say \"hi\ntouch pwned",
		"ls;# it's\ntouch pwned",
		"echo \"$(ls # )\ntouch pwned\n)\"",
		"echo \"$(echo '\"')\"; touch pwned",
		"echo \"$(case x in x) touch pwned;; esac)\"",
	} {
		if !writesPwned(t, cmd) {
			t.Errorf("%q wrote nothing: the case tests nothing", cmd)
		}
		if SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = true, but it writes a file", cmd)
		}
	}
	for _, cmd := range []string{
		"ls # don't recurse\nrm -rf /",
		"# it's a comment\nrm -rf /",
		"myprog <<'EOF'\nit's\nEOF\nrm -rf /",
		"echo \"$(ls # )\nrm -rf /\n)\"",
	} {
		if risk, why := Classify(cmd, root); risk != RiskCatastrophic {
			t.Errorf("Classify(%q) = %v %q, want catastrophic", cmd, risk, why)
		}
	}
	if got := WriteTargets("ls # don't\necho x > f", root); !reflect.DeepEqual(got, []string{"/work/repo/f"}) {
		t.Errorf("WriteTargets = %q", got)
	}
	// A comment runs nothing, and a # inside a word starts none.
	for _, cmd := range []string{"ls # rm -rf /", "ls # don't", "# don't\nls", "echo a#b 'c # d'", "echo ${#PATH} ${PATH# /}"} {
		if risk, why := Classify(cmd, root); risk != RiskOrdinary {
			t.Errorf("Classify(%q) = %v %q, want ordinary", cmd, risk, why)
		}
		if !SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = false", cmd)
		}
	}
	for in, want := range map[string][]string{
		"a # b; c\nd":     {"a ", "d"},
		"a#b;c":           {"a#b", "c"},
		"a \\\n#b\nc":     {"a ", "c"},
		"(a)#b\nc":        {" a ", "c"},
		`echo "x # y"; z`: {`echo "x # y"`, " z"},
		"echo ${x# y}; z": {"echo ${x# y}", " z"},
		"echo $(a)#b\nc":  {"echo $ a #b", "c"},
	} {
		if got := Segments(in); !reflect.DeepEqual(got, want) {
			t.Errorf("Segments(%q) = %q, want %q", in, got, want)
		}
	}
}

// A line that cannot be read to its end is not known to be harmless.
func TestUnreadableLinesAreNotSafeReads(t *testing.T) {
	for _, cmd := range []string{"echo 'a", `echo "a`, "echo $(ls", "echo `ls", "echo $'a", "echo ${x", "ls )", "ls ("} {
		if Understood(cmd) || SafeRead(cmd) {
			t.Errorf("%q: understood=%v safe=%v", cmd, Understood(cmd), SafeRead(cmd))
		}
	}
	for _, cmd := range []string{
		"ls", "echo 'a' \"b\" $'c\\'d'", "f() { ls; }", "case $x in a) ls;; (b|c) pwd;; esac",
		"echo \"${x:-'}\"", "echo \"${x%'}'}\"", "for i in a b; do echo $i; done", "a=(1 2); echo ${a[0]}",
	} {
		if !Understood(cmd) {
			t.Errorf("%q was not understood", cmd)
		}
	}
}

// Commands people run all day, with the classification they had before
// the lexer was shared. safe is what AUTO mode runs without asking.
func TestEverydayCommandsKeepTheirClassification(t *testing.T) {
	posixOnly(t)
	root := "/work/repo"
	for cmd, safe := range map[string]bool{
		"ls -la":                                               true,
		"pwd && ls":                                            true,
		"cat go.mod | head -5":                                 true,
		"echo $((1+2))":                                        true,
		"echo $(( (3 + 4) * 2 ))":                              true,
		"echo \"$((10 / 2))%\"":                                true,
		"grep -rn 'it''s' . 2>/dev/null":                       true,
		"grep -rn \"don't\" src | wc -l":                       true,
		"rg -n 'func (.*) Run' internal":                       true,
		"cat a.txt 2>&1 | tail -20":                            true,
		"ls missing >/dev/null 2>&1 || echo no":                true,
		"echo \"branch: $(git branch --show-current)\"":        true,
		"git status --short && git diff --stat":                true,
		"git log --oneline -20 | cat":                          true,
		"git show HEAD~1:go.mod":                               true,
		"git branch -avv":                                      true,
		"git diff $(git rev-parse HEAD~3)..HEAD":               true,
		"diff <(sort a) <(sort b)":                             true,
		"[ -f go.mod ] && echo yes":                            true,
		"test -d .git || echo 'not a repo'":                    true,
		"printf '%s\\n' a b":                                   true,
		"find . -name '*.go' -not -path './vendor/*'":          true,
		"sort -u names.txt | uniq -c":                          true,
		"date +%Y-%m-%d":                                       true,
		"echo ${HOME}/bin ${PATH%%:*}":                         true,
		"sort -t: -k2,2n f":                                    true,
		"cat <<'EOF'\nhello\nEOF":                              false,
		"go build ./... && go vet ./...":                       false,
		"go test ./... -run 'TestA|TestB' 2>&1 | tail -30":     false,
		"go test ./... # don't cache":                          false,
		"npm ci && npm run build":                              false,
		"pytest -q tests/ -k 'not slow'":                       false,
		"python -m pytest -x 2>&1 | tail -40":                  false,
		"make build && make test":                              false,
		"cargo test --workspace":                               false,
		"git commit -m \"fix: don't panic\"":                   false,
		"git commit -F - <<'EOF'\nfix: don't panic\n\nEOF":     false,
		"git add a.go && git commit -m 'x (y)'":                false,
		"cat > main.go <<'EOF'\npackage main // don't\nEOF":    false,
		"for f in *.go; do gofmt -l \"$f\"; done":              false,
		"if [ -f x ]; then echo y; fi":                         false,
		"x=$(git rev-parse HEAD); echo \"$x\"":                 false,
		"curl -s -o /dev/null -w '%{http_code}' localhost":     false,
		"sed -n '1,20p' main.go":                               false,
		"awk '{print $1}' f | sort -u":                         false,
		"case $1 in a) go test ./...;; *) go vet ./...;; esac": false,
		"docker ps --format '{{.Names}}'":                      false,
	} {
		if risk, why := Classify(cmd, root); risk != RiskOrdinary {
			t.Errorf("Classify(%q) = %v %q, want ordinary", cmd, risk, why)
		}
		if got := SafeRead(cmd); got != safe {
			t.Errorf("SafeRead(%q) = %v, want %v", cmd, got, safe)
		}
		if !Understood(StripHeredocs(cmd)) {
			t.Errorf("%q was not understood", cmd)
		}
	}
}

// Whatever a model writes, reading it ends, and what the splitters return
// is made of bytes that were there.
func FuzzLexers(f *testing.F) {
	for _, s := range []string{
		"ls # don't\nrm x", "echo \"$(echo '\"' `a \\`b\\``)\"", "echo $((1+2)) $((a); b)", "cat <<'EOF'\nx\nEOF",
		"case x in a) b;; esac", "echo ${x:-\"}\"} $'\\'' >&2", "$(($(($(($((", "`\\`\\`", "a \\\n#b", "${ a; }",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 4096 {
			t.Skip()
		}
		for _, seg := range Segments(s) {
			if len(seg) > len(s) {
				t.Fatalf("a segment is longer than its line: %q", seg)
			}
		}
		last := 0
		for _, sp := range lexLine(s).spans {
			if sp.from < last || sp.to < sp.from || sp.to > len(s) {
				t.Fatalf("spans out of order: %+v", sp)
			}
			last = sp.to
		}
		Words(s)
		stripQuoted(s)
		Redirects(s)
		StripHeredocs(s)
		Classify(s, "/work/repo")
		WriteTargets(s, "/work/repo")
		if SafeRead(s) && !Understood(s) {
			t.Fatalf("a safe read that was not understood: %q", s)
		}
	})
}
