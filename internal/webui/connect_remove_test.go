package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/config"
)

func TestWebRemovesASavedProvider(t *testing.T) {
	s, path := firstRun(t)
	cfg := s.opts.Config
	cfg.Provider = "keep"
	s.opts.Provider = "keep"
	for _, n := range []string{"keep", "old"} {
		p := config.Provider{Type: "openai", BaseURL: "http://" + n + "/v1", APIKey: "fake-secret-" + n}
		cfg.Providers[n] = p
		if err := config.UpdateProvider(path, n, p, "m"); err != nil {
			t.Fatal(err)
		}
	}
	get := func() string {
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/connect", nil))
		return w.Body.String()
	}
	if list := get(); !strings.Contains(list, "keep is in use") || strings.Contains(list, "fake-secret") {
		t.Fatalf("list = %s", list)
	}

	// Another site's page may not remove it.
	r := httptest.NewRequest(http.MethodPost, "/api/connect", strings.NewReader(`{"action":"remove","name":"old"}`))
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || cfg.Providers["old"].APIKey == "" {
		t.Fatalf("cross-site remove = %d %s", w.Code, w.Body)
	}

	refused := connectCall(t, s, `{"action":"remove","name":"keep"}`)
	if e, _ := refused["error"].(map[string]any); e == nil || !strings.Contains(e["reason"].(string), "switch to another provider first") {
		t.Fatalf("removing the one in use = %v", refused)
	}
	done := connectCall(t, s, `{"action":"remove","name":"old"}`)
	if done["ok"] != true || done["note"] != "removed old" {
		t.Fatalf("remove = %v", done)
	}
	data, _ := os.ReadFile(path)
	if _, ok := cfg.Providers["old"]; ok || strings.Contains(string(data), "fake-secret-old") {
		t.Fatalf("still saved: %s", data)
	}
	if list := get(); strings.Contains(list, `"name":"old"`) {
		t.Fatalf("still listed: %s", list)
	}
}

func TestWebObserverCannotRemoveAProvider(t *testing.T) {
	e := newCtlEnv(t, 0)
	e.open("watcher", "observer").next(t, "hello", func(env envelope) bool { return env.Type == "hello" })
	code, body, _ := e.call("watcher", "POST", "/api/connect", `{"action":"remove","name":"old"}`)
	conflictOf(t, code, body)
}
