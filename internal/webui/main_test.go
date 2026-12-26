package webui

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points the data and state directories at a scratch directory
// for the whole package. A /clear, /resume or /fork through the web UI
// creates its session under session.Dir(), and a test that did not set
// XDG_DATA_HOME itself (TestSessionChangeStalesEveryLease) wrote one into
// the developer's real sessions directory on every run.
func TestMain(m *testing.M) {
	// A process a live-session test started (live_test.go): it shares the
	// test's directories.
	if os.Getenv(helperEnv) != "" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "janetcode-webui-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "webui tests: scratch directory:", err)
		os.Exit(1)
	}
	for _, v := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME"} {
		if err := os.Setenv(v, dir); err != nil {
			fmt.Fprintln(os.Stderr, "webui tests:", err)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
