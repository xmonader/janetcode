BIN := janetcode
PKG := ./...
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
# Where make install puts the binary; the same place install.sh uses.
BINDIR ?= $(HOME)/.local/bin

.PHONY: ui-live build install test race lint vuln check clean dist run eval eval-baseline eval-train cross harness-bench harness-bench-large \
	md-test ui-a11y build-treesitter test-treesitter ui-test ui-firstrun ui-turn ui-smoke ui-visual ui-shot vscode-test action-test \
	release-evidence repro-check verify-dist release-sign release-gates release-meta

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BIN) ./cmd/$(BIN)

install: build
	@mkdir -p "$(BINDIR)"
	install -m 755 bin/$(BIN) "$(BINDIR)/$(BIN)"
	@echo "installed $(BINDIR)/$(BIN)"

test:
	go test $(PKG)

# Golden corpus for the web markdown renderer: security (no script /
# javascript: hrefs), the inline-code pill regression, fences, tables,
# streaming prefixes. Pure node, no browser.
md-test:
	node internal/webui/uitest/md_test.mjs
	node internal/webui/uitest/diff_test.mjs

# WCAG contrast ratios for every text/background pair the web palette
# uses, light and dark. Pure node.
ui-a11y:
	node internal/webui/uitest/a11y.mjs

# The VS Code extension in a real VS Code (downloaded once into
# editors/vscode/.vscode-test), under a virtual display.
vscode-test:
	cd editors/vscode && npm install --no-audit --no-fund && node test/extension.test.js && xvfb-run -a node test/e2e/run.js

# The GitHub Action (action.yml) end to end in a runner container with
# nektos/act: needs act, docker and OPENAI_API_KEY/OPENAI_BASE_URL (see
# ci/action/act/run.sh).
action-test:
	ci/action/act/run.sh

race:
	go test -race $(PKG)

# staticcheck is optional locally (go install honnef.co/go/tools/cmd/staticcheck@latest)
# but the gate fails on its findings whenever it is installed, so CI and a
# developer with it on PATH see the same bar.
STATICCHECK := $(shell command -v staticcheck 2>/dev/null || ls $(HOME)/go/bin/staticcheck 2>/dev/null)

lint:
	go vet $(PKG)
	@if [ -n "$(STATICCHECK)" ]; then $(STATICCHECK) $(PKG); else echo "staticcheck not installed; skipping"; fi

# Known vulnerabilities this module can reach, in its dependencies and in
# the Go toolchain that go.mod names. Needs the network for the database.
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.11.0

vuln:
	go run $(GOVULNCHECK) $(PKG)

# The ordinary gate: formatting, vet, the tests, and the other two
# platforms compile-checked. The cross-compile belongs here rather than
# only in `cross`, because a build-tagged file that compiles on one OS
# and not another — bash_windows.go and its neighbours — is otherwise
# found by whoever happens to run `make cross`, which is nobody, and
# then by a user. `gofmt -l` prints and exits 0, so it is gated by hand.
check: lint test md-test ui-a11y
	@test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; exit 1; }
	GOOS=windows GOARCH=amd64 go vet $(PKG)
	GOOS=windows GOARCH=amd64 go build $(PKG)
	GOOS=darwin GOARCH=arm64 go vet $(PKG)

# Live behaviour tests against the configured provider (costs money).
# EVAL_ONLY=go,files narrows by task name or tag; EVAL_JOBS sets parallelism;
# EVAL_RUNS repeats each task; EVAL_OFF=coach,prune ablates behaviours;
# EVAL_ROUTE=<model> sets route_cheap for the run (experimental step
# routing, see docs/manual/evals.md); EVAL_COMPARE=evals/baseline.json
# prints a paired comparison.
eval: build
	./bin/$(BIN) --eval evals --eval-jobs $${EVAL_JOBS:-2} --eval-runs $${EVAL_RUNS:-1} \
		$${EVAL_ONLY:+--eval-only $$EVAL_ONLY} $${EVAL_OFF:+--eval-off $$EVAL_OFF} \
		$${EVAL_ROUTE:+--eval-route $$EVAL_ROUTE} \
		$${EVAL_COMPARE:+--eval-compare $$EVAL_COMPARE} $${EVAL_LABEL:+--eval-label $$EVAL_LABEL} \
		--eval-json $${EVAL_JSON:-evals/last-results.json}

# Save the last run as the baseline that later runs compare against.
eval-baseline:
	cp evals/last-results.json evals/baseline.json

## Train the trajectory critic from eval result files (FILES=a.json,b.json or a directory).
eval-train: build
	./bin/janetcode --eval-train $(or $(FILES),evals)

# With tree-sitter grammars compiled in: the repository map then reads
# Python, JavaScript, TypeScript, Rust and C with real parsers instead of
# regular expressions. Needs cgo and a C toolchain, which is why it is not
# the default build.
build-treesitter:
	CGO_ENABLED=1 go build -tags treesitter -ldflags "$(LDFLAGS)" -o bin/$(BIN) ./cmd/$(BIN)

test-treesitter:
	CGO_ENABLED=1 go test -tags treesitter ./internal/treesitter/ ./internal/repomap/

# Cross-compile checks; Windows and macOS are built, not run, here.
cross:
	GOOS=windows GOARCH=amd64 go build ./...
	GOOS=darwin GOARCH=arm64 go build ./...

# Live 01–20 × six-harness benchmark (needs DASHSCOPE_API_KEY or OPENAI_API_KEY).
harness-bench: build
	go test ./internal/eval -count=1 -run 'TestBatchesOfFive|TestAggregate'
	go build -o bin/harnessbench ./cmd/harnessbench
	./bin/harnessbench --evals evals --out docs/benchmarks/harnesses

# Five large evals (~1M cumulative tokens) × five harnesses (no openclaw).
harness-bench-large: build
	go test ./internal/eval -count=1 -run 'TestLarge'
	go build -o bin/harnessbench ./cmd/harnessbench
	./bin/harnessbench --filter large --evals evals/large --out docs/benchmarks/harnesses/large --timeout 20m --janetcode bin/janetcode

# Browser-level UI checks: boots the webui against a stub provider in a
# scratch config and drives it with headless Chrome over CDP — toggles,
# drag-resize, drawer stacking. Needs node >= 22 (global WebSocket) and
# a chrome binary (CHROME=/path/to/chrome if not on PATH).
UI_PORT ?= 18991
# Chrome's debug port for ui-test, ui-visual and ui-shot; give each
# concurrent run (another worktree) its own.
UI_CDP_PORT ?= 9223
# The model ui-test talks to: interact.mjs answers there, with an error.
UI_MODEL_PORT ?= 18999
export UI_CDP_PORT
UI_VISUAL_CDP_PORT ?= 9224
# The web UI requires its access token; the ui-* runs fix it so the
# browser can be pointed at the link.
UI_TOKEN := uitest-token
CHROME ?= google-chrome
ui-test: build
	@tmp=$$(mktemp -d); trap 'pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; pkill -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; sleep 0.3; pkill -9 -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; rm -rf $$tmp 2>/dev/null' EXIT INT TERM; mkdir -p $$tmp/janetcode; \
	printf '%s' '{"provider":"stub","model":"stub/stub-model","providers":{"stub":{"type":"openai","base_url":"http://127.0.0.1:$(UI_MODEL_PORT)/v1","api_key":"sk-test","models":["stub-model"]}}}' > $$tmp/janetcode/config.json; \
	XDG_CONFIG_HOME=$$tmp XDG_DATA_HOME=$$tmp JANETCODE_WEB_TOKEN=$(UI_TOKEN) ./bin/janetcode --web --web-addr 127.0.0.1:$(UI_PORT) >/dev/null 2>&1 & \
	srv=$$!; \
	for i in $$(seq 1 40); do curl -s -o /dev/null http://127.0.0.1:$(UI_PORT)/ && break; sleep 0.5; done; \
	$(CHROME) --headless=new --no-sandbox --disable-gpu --window-size=1440,900 --remote-debugging-port=$(UI_CDP_PORT) --user-data-dir=$$tmp/chrome about:blank >/dev/null 2>&1 & \
	chr=$$!; \
	UI_MODEL_PORT=$(UI_MODEL_PORT) node internal/webui/uitest/interact.mjs http://127.0.0.1:$(UI_PORT)/?token=$(UI_TOKEN) $$tmp/janetcode/sessions; \
	rc=$$?; kill $$srv $$chr 2>/dev/null; wait $$srv $$chr 2>/dev/null; exit $$rc

# First run in a real browser: --web with no config and no key opens on
# the connect form; a rejected key is said, a good one connects and is
# saved. env -i keeps the developer's own API keys out of the run.
UI_FIRSTRUN_PORT ?= 18993
ui-firstrun: build
	@tmp=$$(mktemp -d); trap 'pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; pkill -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; sleep 0.3; pkill -9 -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; rm -rf $$tmp 2>/dev/null' EXIT INT TERM; \
	env -i HOME=$$tmp PATH=$$PATH XDG_CONFIG_HOME=$$tmp XDG_DATA_HOME=$$tmp JANETCODE_WEB_TOKEN=$(UI_TOKEN) ./bin/janetcode --web --web-addr 127.0.0.1:$(UI_FIRSTRUN_PORT) </dev/null >$$tmp/server.log 2>&1 & \
	srv=$$!; \
	for i in $$(seq 1 40); do curl -s -o /dev/null http://127.0.0.1:$(UI_FIRSTRUN_PORT)/ && break; sleep 0.5; done; \
	$(CHROME) --headless=new --no-sandbox --disable-gpu --window-size=1440,900 --remote-debugging-port=9225 --user-data-dir=$$tmp/chrome about:blank >/dev/null 2>&1 & \
	chr=$$!; \
	node internal/webui/uitest/firstrun.mjs http://127.0.0.1:$(UI_FIRSTRUN_PORT)/?token=$(UI_TOKEN) 9225 18994 $$tmp/janetcode/config.json; \
	rc=$$?; [ $$rc = 0 ] || cat $$tmp/server.log; kill $$srv $$chr 2>/dev/null; wait $$srv $$chr 2>/dev/null; rm -rf $$tmp 2>/dev/null; exit $$rc

# Real turns in a real browser: the server talks to a scripted model
# (turn.mjs starts it), so the permission round trip, the file written by
# the real tool and the /events replay after a reload are all exercised.
UI_TURN_PORT ?= 18995
UI_TURN_MODEL_PORT ?= 18996
UI_TURN_CDP_PORT ?= 9226
ui-turn: build
	@tmp=$$(mktemp -d); trap 'pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; pkill -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; sleep 0.3; pkill -9 -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; rm -rf $$tmp 2>/dev/null' EXIT INT TERM; mkdir -p $$tmp/janetcode $$tmp/work; \
	printf '%s' '{"provider":"scripted","model":"scripted/turn-model","providers":{"scripted":{"type":"openai","base_url":"http://127.0.0.1:$(UI_TURN_MODEL_PORT)/v1","api_key":"sk-test","models":["turn-model"]}}}' > $$tmp/janetcode/config.json; \
	(cd $$tmp/work && env -i HOME=$$tmp PATH=$$PATH XDG_CONFIG_HOME=$$tmp XDG_DATA_HOME=$$tmp XDG_STATE_HOME=$$tmp JANETCODE_WEB_TOKEN=$(UI_TOKEN) $(CURDIR)/bin/janetcode --web --web-addr 127.0.0.1:$(UI_TURN_PORT) </dev/null >$$tmp/server.log 2>&1) & \
	srv=$$!; \
	for i in $$(seq 1 40); do curl -s -o /dev/null http://127.0.0.1:$(UI_TURN_PORT)/ && break; sleep 0.5; done; \
	$(CHROME) --headless=new --no-sandbox --disable-gpu --window-size=1440,900 --remote-debugging-port=$(UI_TURN_CDP_PORT) --user-data-dir=$$tmp/chrome about:blank >/dev/null 2>&1 & \
	chr=$$!; \
	node internal/webui/uitest/turn.mjs http://127.0.0.1:$(UI_TURN_PORT)/?token=$(UI_TOKEN) $(UI_TURN_CDP_PORT) $(UI_TURN_MODEL_PORT) $$tmp/work; \
	rc=$$?; [ $$rc = 0 ] || tail -40 $$tmp/server.log; pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; wait $$srv $$chr 2>/dev/null; rm -rf $$tmp 2>/dev/null; exit $$rc

# Live sessions in a real browser: real child processes behind one page,
# against a scripted model (live.mjs starts both the model and the server).
UI_LIVE_PORT ?= 19011
UI_LIVE_MODEL_PORT ?= 19012
UI_LIVE_CDP_PORT ?= 9236
ui-live: build
	@tmp=$$(mktemp -d); trap 'kill $$chr 2>/dev/null; pkill -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; sleep 0.3; pkill -9 -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; rm -rf $$tmp 2>/dev/null' EXIT INT TERM; mkdir -p $$tmp/janetcode $$tmp/work; \
	printf '%s' '{"provider":"scripted","model":"scripted/live-model","providers":{"scripted":{"type":"openai","base_url":"http://127.0.0.1:$(UI_LIVE_MODEL_PORT)/v1","api_key":"sk-test","models":["live-model"]}}}' > $$tmp/janetcode/config.json; \
	$(CHROME) --headless=new --no-sandbox --disable-gpu --window-size=1440,900 --remote-debugging-port=$(UI_LIVE_CDP_PORT) --user-data-dir=$$tmp/chrome about:blank >/dev/null 2>&1 & \
	chr=$$!; \
	env -i HOME=$$tmp PATH=$$PATH SHELL=/bin/sh XDG_CONFIG_HOME=$$tmp XDG_DATA_HOME=$$tmp XDG_STATE_HOME=$$tmp JANETCODE_WEB_TOKEN=$(UI_TOKEN) UI_LIVE_SHOT="$(UI_LIVE_SHOT)" UI_TRACE="$(UI_TRACE)" $$(command -v node) internal/webui/uitest/live.mjs $(CURDIR)/bin/janetcode $(UI_LIVE_PORT) $(UI_LIVE_CDP_PORT) $(UI_LIVE_MODEL_PORT) $$tmp/work; \
	rc=$$?; kill $$chr 2>/dev/null; wait $$chr 2>/dev/null; exit $$rc

# Console-error smoke test: every view of the web UI is opened in headless
# Chrome against a real --web and a fake model; any console error,
# exception, unhandled rejection or failed same-origin request fails it, as
# does a view missing its key element (smoke.mjs).
UI_SMOKE_PORT ?= 18997
UI_SMOKE_MODEL_PORT ?= 18998
UI_SMOKE_CDP_PORT ?= 9227
ui-smoke: build
	@tmp=$$(mktemp -d); trap 'pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; pkill -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; sleep 0.3; pkill -9 -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; rm -rf $$tmp 2>/dev/null' EXIT INT TERM; mkdir -p $$tmp/janetcode $$tmp/work; \
	printf '%s' '{"provider":"smoke","model":"smoke/smoke-model","providers":{"smoke":{"type":"openai","base_url":"http://127.0.0.1:$(UI_SMOKE_MODEL_PORT)/v1","api_key":"sk-test","models":["smoke-model"]}}}' > $$tmp/janetcode/config.json; \
	(cd $$tmp/work && env -i HOME=$$tmp PATH=$$PATH XDG_CONFIG_HOME=$$tmp XDG_DATA_HOME=$$tmp XDG_STATE_HOME=$$tmp JANETCODE_WEB_TOKEN=$(UI_TOKEN) $(CURDIR)/bin/janetcode --web --web-addr 127.0.0.1:$(UI_SMOKE_PORT) </dev/null >$$tmp/server.log 2>&1) & \
	srv=$$!; \
	for i in $$(seq 1 40); do curl -s -o /dev/null http://127.0.0.1:$(UI_SMOKE_PORT)/ && break; sleep 0.5; done; \
	$(CHROME) --headless=new --no-sandbox --disable-gpu --window-size=1440,900 --remote-debugging-port=$(UI_SMOKE_CDP_PORT) --user-data-dir=$$tmp/chrome about:blank >/dev/null 2>&1 & \
	chr=$$!; \
	node internal/webui/uitest/smoke.mjs http://127.0.0.1:$(UI_SMOKE_PORT)/?token=$(UI_TOKEN) $(UI_SMOKE_CDP_PORT) $(UI_SMOKE_MODEL_PORT) $$tmp/janetcode/sessions; \
	rc=$$?; [ $$rc = 0 ] || tail -40 $$tmp/server.log; pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; wait $$srv $$chr 2>/dev/null; rm -rf $$tmp 2>/dev/null; exit $$rc

# Visual regression gate: boots the webui like ui-test, shoots every state
# shot.mjs knows (fed from a fake event stream, so the pixels are the same
# every run), and compares each with internal/webui/uitest/baseline/.
# A changed state fails and leaves a .diff.png beside the new shot.
# make ui-visual UPDATE=1 accepts the new shots as the baseline.
UI_VISUAL_PORT ?= 18992
ui-visual: build
	@tmp=$$(mktemp -d); trap 'pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; pkill -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; sleep 0.3; pkill -9 -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; rm -rf $$tmp 2>/dev/null' EXIT INT TERM; mkdir -p $$tmp/janetcode $$tmp/shots; \
	printf '%s' '{"provider":"stub","model":"stub/stub-model","providers":{"stub":{"type":"openai","base_url":"http://127.0.0.1:9/v1","api_key":"sk-test","models":["stub-model"]}}}' > $$tmp/janetcode/config.json; \
	XDG_CONFIG_HOME=$$tmp XDG_DATA_HOME=$$tmp JANETCODE_WEB_TOKEN=$(UI_TOKEN) ./bin/janetcode --web --web-addr 127.0.0.1:$(UI_VISUAL_PORT) >/dev/null 2>&1 & \
	srv=$$!; \
	for i in $$(seq 1 40); do curl -s -o /dev/null http://127.0.0.1:$(UI_VISUAL_PORT)/ && break; sleep 0.5; done; \
	$(CHROME) --headless=new --no-sandbox --disable-gpu --hide-scrollbars --force-device-scale-factor=1 --window-size=1440,900 --remote-debugging-port=$(UI_VISUAL_CDP_PORT) --user-data-dir=$$tmp/chrome about:blank >/dev/null 2>&1 & \
	chr=$$!; \
	node internal/webui/uitest/shot.mjs http://127.0.0.1:$(UI_VISUAL_PORT)/?token=$(UI_TOKEN) $$tmp/shots $(UI_VISUAL_CDP_PORT) >/dev/null && \
	node internal/webui/uitest/shotdiff.mjs $(UI_VISUAL_CDP_PORT) $$tmp/shots internal/webui/uitest/baseline $(if $(UPDATE),--update); \
	rc=$$?; kill $$srv $$chr 2>/dev/null; wait $$srv $$chr 2>/dev/null; \
	if [ $$rc -ne 0 ]; then mkdir -p ui-shots && cp $$tmp/shots/* ui-shots/ && echo "new shots and diffs copied to ui-shots/"; fi; \
	rm -rf $$tmp 2>/dev/null; exit $$rc

# Screenshot the RUNNING webui (UI_URL) into ui-shots/ for visual review.
ui-shot:
	@mkdir -p ui-shots; tmp=$$(mktemp -d); trap 'pkill -P $$srv 2>/dev/null; kill $$srv $$chr 2>/dev/null; pkill -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; sleep 0.3; pkill -9 -f -- "-[-]user-data-dir=$$tmp/chrome" 2>/dev/null; rm -rf $$tmp 2>/dev/null' EXIT INT TERM; \
	$(CHROME) --headless=new --no-sandbox --disable-gpu --window-size=1440,900 --remote-debugging-port=$(UI_CDP_PORT) --user-data-dir=$$tmp/chrome about:blank >/dev/null 2>&1 & \
	chr=$$!; \
	node internal/webui/uitest/shot.mjs $(or $(UI_URL),http://127.0.0.1:8787/) ui-shots; \
	rc=$$?; kill $$chr 2>/dev/null; wait $$chr 2>/dev/null; exit $$rc

clean:
	rm -rf bin dist

# Release binaries for every platform janetcode ships on, pure Go (the
# tree-sitter build needs cgo and stays a from-source option), with a
# SHA256SUMS file to check them against. make dist VERSION=v0.3.0
DIST_TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64
dist:
	rm -rf dist && mkdir -p dist
	@set -e; for t in $(DIST_TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		out=dist/$(BIN)-$(VERSION)-$$os-$$arch$$ext; \
		echo "  $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o $$out ./cmd/$(BIN); \
	done
	cd dist && sha256sum $(BIN)-* > SHA256SUMS

# Release evidence (all local; see docs/manual/security.md). The tool is
# cmd/releasepkg, standard library only. Run make dist VERSION=vX.Y.Z first.
RELPKG := go run ./cmd/releasepkg

# Modules with no recognisable licence file that a person has read and accepted.
# go-localereader ships no LICENSE file; its README declares MIT.
LICENSE_ACCEPTED := github.com/mattn/go-localereader

# Provenance, SBOM, licence inventory and checksums, derived from the
# binaries in dist/. Refuses binaries built from a modified tree.
release-evidence:
	$(RELPKG) licenses -dist dist -allow-unknown $(LICENSE_ACCEPTED)
	$(RELPKG) provenance -dist dist -version $(VERSION)
	$(RELPKG) sbom -dist dist -version $(VERSION)
	$(RELPKG) report -dist dist
	$(RELPKG) sums -dist dist

# Check dist/ as a user would: sums, provenance against the embedded build
# info, and the signature when there is one. SIGNER pins the key.
verify-dist:
	$(RELPKG) verify -dist dist $(if $(SIGNER),-require-signature -fingerprint $(SIGNER))

# Detached signature over SHA256SUMS. GPG_KEY names the key.
release-sign:
	@test -n "$(GPG_KEY)" || { echo "set GPG_KEY=<key id or fingerprint>"; exit 1; }
	gpg --batch --yes --local-user $(GPG_KEY) --armor --detach-sign -o dist/SHA256SUMS.asc dist/SHA256SUMS

# Run every gate in the table in cmd/releasepkg/gates.go and record the
# commit and result of each in dist/gates.json.
release-gates:
	$(RELPKG) gates -out dist/gates.json

# Build the release binaries twice, here and from a fresh clone at another
# path with an empty build cache, and require identical bytes. The tree
# must be clean: uncommitted changes are not in the clone.
REPRO_DIR := $(or $(TMPDIR),/tmp)/janetcode-repro
repro-check:
	@test -z "$$(git status --porcelain)" || { echo "repro-check needs a clean tree (uncommitted changes are not in the clone)"; git status --short | head; exit 1; }
	$(MAKE) dist VERSION=$(VERSION)
	rm -rf $(REPRO_DIR) && git clone -q --no-hardlinks . $(REPRO_DIR)
	cd $(REPRO_DIR) && GOCACHE=$$(mktemp -d) $(MAKE) dist VERSION=$(VERSION)
	@set -e; for f in dist/$(BIN)-*; do \
		b=$$(basename $$f); \
		a=$$(sha256sum $$f | cut -d' ' -f1); c=$$(sha256sum $(REPRO_DIR)/dist/$$b | cut -d' ' -f1); \
		if [ "$$a" = "$$c" ]; then echo "  same  $$b"; else echo "  DIFFERENT  $$b"; fail=1; fi; \
	done; rm -rf $(REPRO_DIR); test -z "$$fail"

# Fails when docs/manual/security.md has drifted from the implementation.
release-meta:
	go test ./cmd/releasepkg -count=1

run: build
	./bin/$(BIN)
