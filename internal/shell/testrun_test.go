package shell

import "testing"

func TestGitMovesFiles(t *testing.T) {
	for line, want := range map[string]bool{
		"git checkout -q main && go test": true, "git checkout -b x origin/x": true, "git -C sub stash pop": true, "git switch main": true,
		"git checkout -q -b mine && sed -i s/a/b/ f": false, "git checkout -b mine 2>&1 && make": false, "git switch -c mine > /dev/null": false,
		"git checkout -b mine main 2>&1": true, "git stash list": false, "git stash show -p": false, "git stash": true, "git stash -q": true,
		"git reset -q": false, "git reset -q HEAD~1": false, "git reset --soft HEAD~1": false, "git reset -q --hard HEAD~1": true, "git reset --keep x": true, "git switch -c mine": false, "git commit -am x": false, "git apply p": false,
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
		{`git apply x.patch && go build ./... && go test ./... | tail`, `go test ./...`},
		{`cd sub; export A=1; . venv/bin/activate; sed -i 's/a && b/c/' tests/x.py; pytest -q`, `cd sub && export A=1 && . venv/bin/activate && pytest -q`},
		{`git checkout -q -- . && go test ./...`, `go test ./...`},
		{`mv a.py b.py && python test_ini.py`, `python test_ini.py`},
		{`A=1 B=2 && cp x y && A=3 go test ./...`, `A=1 B=2 && A=3 go test ./...`},
		{`sed -i 's/6/5/' tests/check.sh`, ``},
		{`perl -pi -e 's/6/5/' m_test.go && go test ./...`, `go test ./...`},
		{`python3 fix_tests.py && pytest -q`, `pytest -q`},
		{`python3 -c "open('test_a.py','w')" && python3 -m pytest`, `python3 -m pytest`},
		{`rm x && python3 -u run_tests.py`, `python3 -u run_tests.py`},
		{`rm x && python manage.py test app && node --test && bun test`, `python manage.py test app && node --test && bun test`},
		{`perl -pi -e 's/6/5/' m_test.go`, ``},
		{`sh fix_tests.sh && go test ./...`, `go test ./...`},
		{`patch -p1 < test.patch && gofmt -w m_test.go && ruff check --fix . && make test`, `make test`},
		{`truncate -s0 m_test.go; FOO=1 git apply test.patch; FOO=1 timeout 60 go test ./...`, `FOO=1 timeout 60 go test ./...`},
		{`rm x; make lint 2>&1 | tail -3; go test ./...`, `go test ./...`},
		{`rm x; go test ./a; go test ./b`, `go test ./b`},
		{`rm x && go test ./a && npm run test:unit`, `go test ./a && npm run test:unit`},
		{`rm x && npx jest -u`, ``},
		{`rm x && sh tests/check.sh`, `sh tests/check.sh`},
		{`sh tests/update.sh && ./tests/run.sh`, `./tests/run.sh`},
		{`rm x && uv run pytest -q`, `uv run pytest -q`},
		{`rm x && ./run_tests.sh && cargo nextest run`, `./run_tests.sh && cargo nextest run`},
		{`(cd a && go build ./... && go test ./...)`, `(cd a && go build ./... && go test ./...)`},
		{`cp a tests/b && ls tests`, ``},
		{`rm x || go test ./...`, ``},
		{`(rm x; go test ./...)`, ``},
		{`for f in a b; do rm $f; done; go test ./...`, ``},
		{"cat > m_test.go <<'E'\npackage m\nE\ngo test ./...", ``},
		// A task runner's other tasks do things too, once.
		{`npm publish && npm test`, `npm test`},
		{`npm ci && npm run build && npm run test:unit`, `npm run test:unit`},
		{`go run ./cmd/migrate && go test ./...`, `go test ./...`},
		{`go vet ./... && go test ./...`, `go vet ./... && go test ./...`},
		{`cargo publish && cargo +nightly test`, `cargo +nightly test`},
		{`make deploy && go test ./...`, `go test ./...`},
		{`make && make test`, `make test`},
		{`(make deploy && go test ./...)`, ``},
		{`make -j8 build test`, `make -j8 build test`},
		{`make -C sub test V=1`, `make -C sub test V=1`},
		{`npm --prefix web test -- --run`, `npm --prefix web test -- --run`},
		{`yarn workspace web test`, `yarn workspace web test`},
		{`pnpm -r run test`, `pnpm -r run test`},
		{`go -C sub test ./...`, `go -C sub test ./...`},
		{`gradle test --tests Foo`, `gradle test --tests Foo`},
		{`mvn -q -pl core test`, `mvn -q -pl core test`},
		{`npm publish --tag test`, ``},
		{`gradle publish -x test`, ``},
		{`just deploy test`, ``},
		{`make -C tests clean`, ``},
		{`go run ./x test`, ``},
		{`npm run test:update`, ``},
		{`cargo insta test --accept`, ``},
		// Runs that rewrite what they expect prove nothing.
		{`go test ./... -update=true`, ``},
		{`npx jest --updateSnapshot=true`, ``},
		{`UPDATE_SNAPSHOTS=1 pytest`, ``},
		{`export UPDATE_GOLDEN=1; go test ./...`, ``},
		{`NO_UPDATE_NOTIFIER=1 npm test`, `NO_UPDATE_NOTIFIER=1 npm test`},
		{`rm x && node m.test.js`, `node m.test.js`},
		{`rm x && node test/index.js`, `node test/index.js`},
		{`rm x && coverage run --source x -m pytest`, `coverage run --source x -m pytest`},
		{`rm x && python -m coverage run -m pytest`, `python -m coverage run -m pytest`},
		{`rm x && python -W error -m pytest`, `python -W error -m pytest`},
		{`rm x && python -X dev -m unittest`, `python -X dev -m unittest`},
		{`rm x && uv run --with hypothesis pytest`, `uv run --with hypothesis pytest`},
		{`rm x && python -m tests.test_ini`, `python -m tests.test_ini`},
		{`python -m tests.regenerate`, ``},
		{`coverage erase`, ``},
		{`echo hi`, ``},
		{``, ``},
	} {
		got, ok := TestRunOf(c.line)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("TestRunOf(%q) = %q, %v; want %q", c.line, got, ok, c.want)
		}
	}
}
