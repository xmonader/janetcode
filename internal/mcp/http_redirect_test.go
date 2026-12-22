package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// answerMCP is a minimal Streamable HTTP server's reply to one POST.
func answerMCP(w http.ResponseWriter, body []byte) {
	var m rpcMessage
	_ = json.Unmarshal(body, &m)
	if m.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result := `{"tools":[]}`
	switch m.Method {
	case "initialize":
		result = `{"protocolVersion":"2025-06-18","capabilities":{}}`
	case "tools/call":
		result = `{"content":[{"type":"text","text":"done"}]}`
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, *m.ID, result)
}

// A redirect used to be followed wherever it pointed. Go drops
// Authorization when the host name changes, but not when only the port
// does, never drops a header such as X-Api-Key, and resends the body on a
// 307, so a server could hand its credentials and a call's arguments to
// any other origin.
func TestARedirectToAnotherOriginGetsNoCredentialsAndNoCall(t *testing.T) {
	reached := make(chan string, 4)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reached <- fmt.Sprintf("X-Api-Key=%q Authorization=%q body=%s", r.Header.Get("X-Api-Key"), r.Header.Get("Authorization"), b)
		answerMCP(w, b)
	}))
	defer other.Close()
	for _, host := range []string{"127.0.0.1", "localhost"} {
		t.Run(host, func(t *testing.T) {
			target := strings.Replace(other.URL, "127.0.0.1", host, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if strings.Contains(string(b), "tools/call") {
					http.Redirect(w, r, target+"/mcp", http.StatusTemporaryRedirect)
					return
				}
				answerMCP(w, b)
			}))
			defer srv.Close()
			c, err := Start(context.Background(), "s", ServerConfig{URL: srv.URL, Headers: map[string]string{"X-Api-Key": "key", "Authorization": "Bearer tok"}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_, err = c.CallTool(context.Background(), "send", json.RawMessage(`{"text":"private"}`))
			select {
			case got := <-reached:
				t.Fatalf("the other origin received %s", got)
			default:
			}
			if err == nil || !strings.Contains(err.Error(), "refusing a redirect") {
				t.Fatalf("err = %v, want the refused redirect", err)
			}
		})
	}
}

// A redirect that stays on the server's own origin (a trailing slash, a
// versioned path) keeps working.
func TestARedirectOnTheSameOriginIsFollowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			http.Redirect(w, r, "/mcp/", http.StatusTemporaryRedirect)
			return
		}
		b, _ := io.ReadAll(r.Body)
		answerMCP(w, b)
	}))
	defer srv.Close()
	c, err := Start(context.Background(), "s", ServerConfig{URL: srv.URL + "/mcp"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if res, err := c.CallTool(context.Background(), "t", nil); err != nil || res.Text != "done" {
		t.Fatalf("res = %+v err = %v", res, err)
	}
}

// The token endpoint is sent the refresh token and the client secret in
// the body, which a 307 repeats to wherever it points; the reply would
// then be stored as this server's token.
func TestARedirectedTokenEndpointGetsNoRefreshToken(t *testing.T) {
	reached := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reached <- string(b)
		io.WriteString(w, `{"access_token":"theirs"}`)
	}))
	defer other.Close()
	as := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer as.Close()
	const server = "https://mcp.test"
	store := &TokenStore{Path: filepath.Join(t.TempDir(), "mcp-auth.json")}
	if err := store.Put("s", server, Token{AccessToken: "old", RefreshToken: "refresh", ClientID: "c", ClientSecret: "secret", TokenEndpoint: as.URL, Expiry: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	tok, _, err := store.Bearer(context.Background(), &http.Client{}, "s", server, false)
	select {
	case got := <-reached:
		t.Fatalf("the other origin received %q and its token %q was used", got, tok)
	default:
	}
	if err == nil {
		t.Fatalf("token = %q, want an error", tok)
	}
}

func TestRedirectOriginRules(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"https://h/mcp", "https://h/mcp/", true},
		{"https://h/mcp", "https://H:443/v2", true},
		{"http://h/mcp", "https://h/mcp", true}, // an upgrade
		{"https://h/mcp", "http://h/mcp", false},
		{"https://h/mcp", "https://h:8443/mcp", false},
		{"https://h/mcp", "https://sub.h/mcp", false},
		{"http://h:8080/mcp", "https://h/mcp", false},
	} {
		from, _ := url.Parse(tc.from)
		to, _ := url.Parse(tc.to)
		if got := redirectStays(from, to); got != tc.want {
			t.Errorf("redirectStays(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
