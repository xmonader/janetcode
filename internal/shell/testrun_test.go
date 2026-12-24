package shell

import "testing"

func TestGitMovesFiles(t *testing.T) {
	for line, want := range map[string]bool{
		"git checkout -q main && go test": true, "git checkout -b x origin/x": true, "git -C sub stash pop": true, "git switch main": true,
		"git checkout -q -b mine && sed -i s/a/b/ f": false, "git switch -c mine": false, "git commit -am x": false, "git apply p": false,
	} {
		if got := GitMovesFiles(line); got != want {
			t.Errorf("GitMovesFiles(%q) = %v", line, got)
		}
	}
}

func TestTestRunOf(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{`go test ./...`, `go test ./...`},
		{`cd sub && go test ./... 2>&1 | tail -20; echo done`, `cd sub && go test ./... 2>&1 | tail -20; echo done`},
		{`(cd a && pytest) && (cd b && pytest)`, `(cd a && pytest) && (cd b && pytest)`},
		{`sed -i 's/6/5/' m_test.go && go test ./...`, `go test ./...`},
		{`git apply x.patch && go build ./... && go test ./... | tail`, `go build ./... && go test ./...`},
		{`cd sub; export A=1; . venv/bin/activate; sed -i 's/a && b/c/' tests/x.py; pytest -q`, `cd sub && export A=1 && . venv/bin/activate && pytest -q`},
		{`git checkout -q -- . && go test ./...`, `go test ./...`},
		{`mv a.py b.py && python test_ini.py`, `python test_ini.py`},
		{`A=1 B=2 && cp x y && A=3 go test ./...`, `A=1 B=2 && A=3 go test ./...`},
		{`sed -i 's/6/5/' tests/check.sh`, ``},
		{`perl -pi -e 's/6/5/' m_test.go && go test ./...`, `go test ./...`},
		{`python3 fix_tests.py && pytest -q`, `pytest -q`},
		{`python3 -c "open('test_a.py','w')" && python3 -m pytest`, `python3 -m pytest`},
		{`rm x && python3 -u run_tests.py`, `python3 -u run_tests.py`},
		{`rm x; python manage.py test app; node --test; bun test`, `python manage.py test app && node --test && bun test`},
		{`perl -pi -e 's/6/5/' m_test.go`, ``},
		{`cp a tests/b && ls tests`, ``},
		{`rm x || go test ./...`, ``},
		{`(rm x; go test ./...)`, ``},
		{`for f in a b; do rm $f; done; go test ./...`, ``},
		{"cat > m_test.go <<'E'\npackage m\nE\ngo test ./...", ``},
		{`echo hi`, ``},
		{``, ``},
	} {
		got, ok := TestRunOf(c.line)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("TestRunOf(%q) = %q, %v; want %q", c.line, got, ok, c.want)
		}
	}
}
