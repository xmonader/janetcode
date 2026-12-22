package shell

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// curl -fsSLo is how people write it, and only a separate -o was read. The
// option's path reached Classify at best: WriteTargets, which the protected
// paths, the accept-tests lock, /admit and the sandbox's deny globs all
// build on, never listed it.
func TestOutputOptionsAreWritesInEverySpelling(t *testing.T) {
	posixOnly(t)
	root := "/work/repo"
	const out = "/home/dev/x"
	for _, cmd := range []string{
		"curl -o /home/dev/x https://x.test/a",
		"curl -fsSLo /home/dev/x https://x.test/a",
		"curl -so/home/dev/x https://x.test/a",
		"curl --outp /home/dev/x https://x.test/a",
		"curl --output=/home/dev/x https://x.test/a",
		"curl -sD /home/dev/x https://x.test/a",
		"wget -qO /home/dev/x https://x.test/a",
		"wget -nvO /home/dev/x https://x.test/a",
		"wget --output-doc=/home/dev/x https://x.test/a",
		"sort -uo /home/dev/x f",
		"sort --outp=/home/dev/x f",
		"cp f --target-directory=/home/dev/x",
		"cp -rt/home/dev/x f",
		"mv --target=/home/dev/x f",
		"install -m 755 -t/home/dev/x f",
		"dd if=f of=/home/dev/x",
		"go build -o=/home/dev/x .",
		"go build -o /home/dev/x .",
		"gcc -o/home/dev/x a.c",
		"rsync -a --log-file=/home/dev/x a b",
		"sudo curl -so /home/dev/x https://x.test/a",
		"rm -rf {/home/dev/x,/home/dev/y}",
		"touch /home/dev/{w,x}",
		"{touch,/home/dev/x}",
	} {
		if risk, why := Classify(cmd, root); risk != RiskEscapes {
			t.Errorf("Classify(%q) = %v %q, want escapes", cmd, risk, why)
		}
		if got := WriteTargets(cmd, root); !slices.Contains(got, out) {
			t.Errorf("WriteTargets(%q) = %q", cmd, got)
		}
	}
	if risk, _ := Classify("{rm,-rf,/}", root); risk != RiskCatastrophic {
		t.Errorf("{rm,-rf,/}: %v", risk)
	}
	if risk, _ := Classify("rm {a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}", root); risk != RiskUnknown {
		t.Errorf("512 words from one: %v, want unknown", risk)
	}
	// What is not an output option names no write.
	for cmd, want := range map[string][]string{
		"curl -O https://x.test/a":                              nil,
		"curl -s -o /dev/null -w '%{http_code}' https://x.test": nil,
		"curl -so - https://x.test/a":                           nil,
		"curl -H 'x: -o y' -d o=1 -XPOST -b c=o https://x.test": nil,
		"curl --cookie jar https://x.test":                      nil,
		"wget -qO- https://x.test/a":                            nil,
		"wget -nc https://x.test/a":                             nil,
		"go test -overlay o.json -run o ./...":                  nil,
		"go build -o bin/app ./cmd/app":                         {"/work/repo/bin/app"},
		"sort -to -k2 f":                                        nil,
		"gcc -Wall -O2 -c a.c":                                  nil,
		"echo {a,b} {1..3} HEAD@{1} '{x,y}'":                    nil,
		"mkdir -p src/{api,web}":                                {"/work/repo/src/api", "/work/repo/src/web"},
	} {
		if risk, why := Classify(cmd, root); risk != RiskOrdinary {
			t.Errorf("Classify(%q) = %v %q, want ordinary", cmd, risk, why)
		}
		if got := WriteTargets(cmd, root); !reflect.DeepEqual(got, want) {
			t.Errorf("WriteTargets(%q) = %q, want %q", cmd, got, want)
		}
	}
}

func TestCommandArgsExpandsBraces(t *testing.T) {
	for in, want := range map[string]string{
		"a {b,c}d":       "a|bd|cd",
		"{a,b{c,d}}":     "a|bc|bd",
		"{a{b,c}}":       "{ab}|{ac}",
		"{a..c} {1..9}":  "a|b|c|1|9",
		`{"x y",z}`:      "x y|z",
		`'{a,b}' \{a,b}`: "{a,b}|{a,b}",
		"{} {a} ${a,b}":  "{}|{a}|${a,b}",
		"{a,b":           "{a,b",
		"x{,y} ''":       "x|xy|",
	} {
		got, ok := commandArgs(in)
		if !ok || strings.Join(got, "|") != want {
			t.Errorf("commandArgs(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	if SafeRead("sort {-o,out} f") || !SafeRead("ls {a,b}") {
		t.Error("SafeRead does not read braces")
	}
}
