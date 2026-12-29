package shell

import (
	"context"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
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
			t.Logf("this bash does not run the command hidden in %q", cmd)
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
	for _, cmd := range []string{"echo 'a", `echo "a`, "echo $(ls", "echo `ls", "echo $'a", "echo ${x", "ls )", "ls (", "echo \"${x:-'}\"", "f() { ls; }", "ls() ( touch f ); ls", "function ls { touch f; }"} {
		if Understood(cmd) || SafeRead(cmd) {
			t.Errorf("%q: understood=%v safe=%v", cmd, Understood(cmd), SafeRead(cmd))
		}
	}
	for _, cmd := range []string{
		"ls", "echo 'a' \"b\" $'c\\'d'", "case $x in a) ls;; (b|c) pwd;; esac",
		"echo \"${x:-'a'}\"", "echo \"${x%'}'}\"", "for i in a b; do echo $i; done", "a=(1 2); echo ${a[0]}",
	} {
		if !Understood(cmd) {
			t.Errorf("%q was not understood", cmd)
		}
	}
}

// Every spelling of a substitution runs what it holds, and so does an array
// subscript that bash evaluates. These were read as arithmetic, as text, or
// as nothing at all.
func TestEverySubstitutionIsSeen(t *testing.T) {
	posixOnly(t)
	for _, cmd := range []string{
		"echo $((touch pwned); ls)",
		"echo `echo \\`touch pwned\\``",
		"echo \"`echo \\\"\\`touch pwned\\`\\\"`\"",
		"echo $\\\n(touch pwned)",
		"echo ${x:-<(touch pwned)}",
		"printf -v 'a[$(touch pwned)]' x",
		"test -v 'a[$(touch pwned)]'",
		"[ -v 'a[$(touch pwned)]' ]",
		"test $(echo -v) 'a[$(touch pwned)]'",
		"echo ${a['$(touch pwned)']}",
		"echo ${x:=a[\\$(touch pwned)]} $((x))",
		"echo $(( $(printf 'a[\\x24(touch pwned)]') ))",
		"echo $[ $(printf 'a[\\x24(touch pwned)]') ]",
		// What a command prints can be an option of the one it is part of.
		"sort $(printf %s%s -o pwned) f",
		"sort \"$(printf %s%s -o pwned)\" f",
		"sort --key=$(printf '%s %s' 1 --output=pwned) f",
		"sort ${x:--opwned} f",
	} {
		if !writesPwned(t, cmd) {
			t.Logf("this bash does not run the command hidden in %q", cmd)
		}
		if SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = true, but it writes a file", cmd)
		}
	}
	// Only bash 5.3 runs these, so they are not run here.
	for _, cmd := range []string{`echo "${ touch pwned; }"`, `echo "${| touch pwned; }"`, "find . $(printf %s%s -del ete)", `find . "$(cat f)"`} {
		if SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = true", cmd)
		}
	}
	for _, cmd := range []string{
		"echo $((rm -rf /); ls)",
		"echo `echo \\`rm -rf /\\``",
		"echo $\\\n(rm -rf /)",
		"printf -v 'a[$(rm -rf /)]' x",
		`echo "${ rm -rf /; }"`,
	} {
		if risk, why := Classify(cmd, "/work/repo"); risk != RiskCatastrophic {
			t.Errorf("Classify(%q) = %v %q, want catastrophic", cmd, risk, why)
		}
	}
}

// Commands people run all day, with the classification they had before
// the lexer was shared. safe is what AUTO mode runs without asking.
func TestEverydayCommandsKeepTheirClassification(t *testing.T) {
	posixOnly(t)
	root := "/work/repo"
	for cmd, safe := range map[string]bool{
		"ls -la":                                        true,
		"pwd && ls":                                     true,
		"cat go.mod | head -5":                          true,
		"echo $((1+2))":                                 true,
		"echo $(( (3 + 4) * 2 ))":                       true,
		"echo \"$((10 / 2))%\"":                         true,
		"grep -rn 'it''s' . 2>/dev/null":                true,
		"grep -rn \"don't\" src | wc -l":                true,
		"rg -n 'func (.*) Run' internal":                true,
		"cat a.txt 2>&1 | tail -20":                     true,
		"ls missing >/dev/null 2>&1 || echo no":         true,
		"echo \"branch: $(git branch --show-current)\"": true,
		"git status --short && git diff --stat":         true,
		"git log --oneline -20 | cat":                   true,
		"git show HEAD~1:go.mod":                        true,
		"git branch -avv":                               true,
		"git diff $(git rev-parse HEAD~3)..HEAD":        true,
		"git show $(git log -1 --format=%H)":            true, "echo $(( $(stat -c %s f) / 1024 ))": true, "date -d @$(stat -c %Y f)": true,
		// A clone can bring a tag or a branch called --output=f.
		"git log $(git describe --tags --abbrev=0)..HEAD --oneline": false, "git diff $(git rev-parse --abbrev-ref HEAD)": false,
		"git show $(git rev-list -n 1 v1.0)":                   true,
		"git log --since=\"$(date -d yesterday +%F)\"":         true,
		"find ${DIR:-.} -name x":                               true,
		"file $(which go)":                                     true,
		"echo $(( $(date +%s) - 5 ))":                          true,
		"echo $(( $(wc -l < f) + 1 ))":                         true,
		"[ \"$(git rev-parse HEAD)\" = \"$(cat f)\" ] && ls":   true,
		"[ $(ls | wc -l) -gt 3 ] && echo many":                 true,
		"[ -z \"$(git status --porcelain)\" ] && echo clean":   true,
		"date -d \"$(git log -1 --format=%cI)\" +%s":           true,
		"find \"$(git rev-parse --show-toplevel)\" -name x":    true,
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
		"case x in a) b;; esac", "echo ${x:-\"}\"} $'\\'' >&2", "$(($(($(($((", "`\\`\\`", "a \\\n#b", "${ a; }", "{a,{b,c}}{1..3} '' {,}",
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
		commandArgs(s)
		Redirects(s)
		StripHeredocs(s)
		Classify(s, "/work/repo")
		WriteTargets(s, "/work/repo")
		if SafeRead(s) && !Understood(s) {
			t.Fatalf("a safe read that was not understood: %q", s)
		}
	})
}

// saferTokens are what the generated lines below are made of: shell syntax
// that quotes, nests and separates, commands that only print, and one that
// creates a file. Nothing here can do worse than write into the empty
// directory a line is run in.
var saferTokens = []string{
	" ", " ", " ", " ", "\n", "\n", ";", " | ", " && ", "'", "'", `"`, `"`, `\`, "\\\n", "`", "`", "\\`", "$(", "$(", ")", ")", "$((", "))",
	"(", "{ ", "; }", "${", "${x:-", "${x#", "${a[", "]", "}", "$'", `\'`, "{", ",", "}", "{touch,pwned}", "-opwned", " #", "# ", "<(", "$[",
	"echo ", "echo ", "ls ", "cat ", "cat f", "printf ", "test ", "sort ", "-v ", "-o ", "x", "a[", "1", "+", "x=",
	"case x in x) ", ";; esac", "if true; then ", "; fi",
	"touch pwned", "touch pwned", "touch pwned", "\ntouch pwned\n",
}

// What SafeRead calls a read is run, by the shell it is judged for, and has
// to leave the directory as it was. The lines come from a fixed seed.
// JANETCODE_LEX_LINES raises their number for a longer search.
func TestGeneratedSafeReadsWriteNothing(t *testing.T) {
	posixOnly(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	lines := 20000
	if n, err := strconv.Atoi(os.Getenv("JANETCODE_LEX_LINES")); err == nil {
		lines = n
	}
	rng := rand.New(rand.NewPCG(uint64(lines), 7))
	var safe []string
	for range lines {
		line := []string{"echo ", "ls ", "cat f", "printf ", "test ", "sort f "}[rng.IntN(6)]
		for range 3 + rng.IntN(10) {
			line += saferTokens[rng.IntN(len(saferTokens))]
		}
		// Only a line that names the file can write it.
		if strings.Contains(line, "pwned") && SafeRead(line) {
			safe = append(safe, line)
		}
	}
	if len(safe) == 0 {
		t.Fatal("no generated line was a safe read: the test tests nothing")
	}
	// Starting bash is what takes the time, so the lines are shared out, each
	// worker with a directory of its own.
	workers := min(runtime.GOMAXPROCS(0), 8)
	var wg sync.WaitGroup
	for w := range workers {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("b\na\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for i := w; i < len(safe); i += workers {
				runSafeRead(t, bash, dir, safe[i])
			}
		})
	}
	wg.Wait()
	t.Logf("ran %d of %d lines", len(safe), lines)
}

// runSafeRead runs one line in dir, which holds the file f, and reports it
// if anything else is there afterwards.
func runSafeRead(t *testing.T, bash, dir, line string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "-c", line)
	cmd.Dir = dir
	_ = cmd.Run() // most lines are syntax errors; the directory is the answer
	entries, _ := os.ReadDir(dir)
	if len(entries) == 1 {
		return
	}
	t.Errorf("SafeRead(%q) = true, but it wrote a file", line)
	for _, e := range entries {
		if e.Name() != "f" {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// Each line runs touch f in bash, from a place a reader that is off by one
// quote, parenthesis or line takes for text.
var hiddenTouch = []string{
	// Bash opens a string at the ' whatever stands before it in the ${...}.
	`echo "${@#'}"; echo '}"; touch f #'`,
	`echo "${?#'}"; echo '}"; touch f #'`,
	`echo "${x:-'}"; echo '}"; touch f #'`,
	`echo "${x:-'$(touch f)'}"`,
	`echo "${x:-${y:-'$(touch f)'}}"`,
	// A case is a command after these too, and its ) closes nothing.
	`echo "$(time case x in x) touch f;; esac)"`,
	`echo "$(time -p case x in x) touch f;; esac)"`,
	`echo "$(coproc N case x in x) touch f;; esac; wait)"`,
	`echo "$(function g case x in x) touch f;; esac; g)"`,
	`echo "$(if [[ a ]] then case x in x) touch f;; esac fi)"`,
	`echo "$(if { true; } then case x in x) touch f;; esac fi)"`,
	`echo "$(case x in x) case y in y) touch f;; esac esac)"`,
	// The name in front of () is not the command the body runs.
	"ls() ( touch f ); ls",
	"ls () (touch f);ls",
	"function g ( touch f ); g",
	// These have no here-document, or one that ends earlier.
	"(ls)# <<A\ntouch f\nA",
	"ls \\\n# <<A\ntouch f\nA",
	"cat <<\"A B\"\n\"\nx\nA B\ntouch f\nA",
	"cat <<A\nA\\\n\ntouch f\nA",
	"cat <<A\n$\\\n(touch f)\nA",
	"cat <<A\n${ touch f; }\nA",
	"echo $[1<<2]\ntouch f\n2]",
	"((1<<2))\ntouch f\n2",
	// Compound commands.
	"{ touch f; }", "! touch f", "time -p touch f", "if true; then touch f; fi",
	"for i in 1; do touch f; done", "case a in b) ls;; a) touch f;; esac",
}

func TestHiddenCommandsAreFound(t *testing.T) {
	for _, cmd := range hiddenTouch {
		if SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = true", cmd)
		}
		var found func(s string) bool
		found = func(s string) bool {
			outer, bodies := SplitSubstitutions(s)
			for _, c := range append(Segments(outer), InnerCommands(outer)...) {
				if strings.TrimSpace(c) == "touch f" || strings.HasPrefix(strings.TrimSpace(c), "touch f #") {
					return true
				}
			}
			return slices.ContainsFunc(bodies, found)
		}
		if !found(StripHeredocs(cmd)) {
			t.Errorf("%q: touch f was not found in %q", cmd, Segments(StripHeredocs(cmd)))
		}
	}
}

// The list above is worth nothing if bash does not run the touch.
func TestHiddenCommandsRun(t *testing.T) {
	posixOnly(t)
	if err := exec.Command("bash", "-c", "((BASH_VERSINFO[0]*100 + BASH_VERSINFO[1] >= 503))").Run(); err != nil {
		t.Skip("needs bash 5.3, which has every form in the list")
	}
	for _, cmd := range hiddenTouch {
		c := exec.Command("bash", "-c", cmd)
		c.Dir = t.TempDir()
		_ = c.Run()
		if _, err := os.Stat(filepath.Join(c.Dir, "f")); err != nil {
			t.Errorf("bash does not run the touch in %q", cmd)
		}
	}
}

// A line given to a shell with arguments runs with what they hold.
func TestShellArgumentsAreNotSafeReads(t *testing.T) {
	for _, cmd := range []string{
		`bash -c 'sort $1 $2' _ -of f`, `bash -c 'echo $(($1))' _ 'a[$(touch f)]'`,
		"command time -of ls", "command time --outp=f ls",
	} {
		if SafeRead(cmd) {
			t.Errorf("SafeRead(%q) = true", cmd)
		}
	}
	if !SafeRead("bash -c 'sort f'") {
		t.Error("a plain bash -c line is no safe read any more")
	}
	for cmd, want := range map[string]string{
		"git diff --no-index --output=/work/repo/f a b": "/work/repo/f",
		"echo hi > /work/repo/{f..f}":                   "/work/repo/f",
	} {
		if got := WriteTargets(cmd, "/work/repo"); !slices.Contains(got, filepath.FromSlash(want)) {
			t.Errorf("WriteTargets(%q) = %q, want %s", cmd, got, want)
		}
	}
}
