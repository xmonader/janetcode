package tool

import "testing"

func TestReplayableIsAPlainTestRun(t *testing.T) {
	for command, want := range map[string]bool{
		"go test ./...":                         true,
		"go test -race -run TestX ./internal/a": true,
		"go test -run=TestX -v .":               true,
		"cargo test --workspace":                true,
		"pytest -q tests/test_a.py":             true,
		"python3 -m pytest -k name":             true,
		"make test":                             true,
		"npm run test":                          true,

		"git checkout test":                      false,
		"docker compose up test":                 false,
		"go test -coverprofile=cover.out ./...":  false,
		"go test -count=1 ./...":                 false,
		"go test -c ./...":                       false,
		"go test -update ./...":                  false,
		"UPDATE_GOLDEN=1 go test ./...":          false,
		"pytest --junitxml=out.xml":              false,
		"pytest --snapshot-update":               false,
		"cargo test --no-run --message-format x": false,
		"make test install":                      false,
		"npm test -- -u":                         false,
		"go test ./... > out.txt":                false,
		"go test ./...; rm x":                    false,
		"go build ./...":                         false,
		"":                                       false,
	} {
		if got := replayable(command); got != want {
			t.Errorf("replayable(%q) = %v, want %v", command, got, want)
		}
	}
}
