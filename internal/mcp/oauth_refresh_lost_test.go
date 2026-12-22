package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// rotatingServer is a token endpoint that spends a refresh token on its
// first use, as OAuth 2.1 asks of one for public clients. onRefresh, when
// set, runs after the rotation and before the reply.
type rotatingServer struct {
	onRefresh func(n int)

	mu      sync.Mutex
	calls   int
	refresh string
}

func (a *rotatingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	a.mu.Lock()
	a.calls++
	n := a.calls
	good := r.Form.Get("refresh_token") == a.refresh
	next := fmt.Sprintf("refresh-%d", n)
	if good {
		a.refresh = next
	}
	a.mu.Unlock()
	if a.onRefresh != nil {
		a.onRefresh(n)
	}
	if !good {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":"invalid_grant"}`)
		return
	}
	fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":%q,"expires_in":3600}`, n, next)
}

func expiredLogin(t *testing.T, endpoint string) (path, server string) {
	t.Helper()
	path, server = filepath.Join(t.TempDir(), "mcp-auth.json"), "https://mcp.test"
	if err := (&TokenStore{Path: path}).Put("s", server, Token{AccessToken: "old", RefreshToken: "refresh-0", TokenEndpoint: endpoint, Expiry: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return path, server
}

// A turn cancelled while its token was being refreshed threw the reply
// away. The server had already spent the stored refresh token, so the
// next call was refused and the user had to log in again.
func TestACancelledCallDoesNotLoseTheRefreshedToken(t *testing.T) {
	rotated, reply := make(chan struct{}), make(chan struct{})
	as := &rotatingServer{refresh: "refresh-0", onRefresh: func(n int) {
		if n == 1 {
			close(rotated)
			<-reply
		}
	}}
	srv := httptest.NewServer(as)
	defer srv.Close()
	path, server := expiredLogin(t, srv.URL)
	store := &TokenStore{Path: path}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-rotated; cancel() }()
	_, _, cancelled := store.Bearer(ctx, srv.Client(), "s", server, false)
	close(reply)
	tok, _, err := store.Bearer(context.Background(), srv.Client(), "s", server, false)
	if err != nil || tok != "access-1" {
		t.Fatalf("the next call got token %q, err = %v", tok, err)
	}
	// The user's cancel is answered at once, not when the server replies.
	if !errors.Is(cancelled, context.Canceled) {
		t.Fatalf("the cancelled call returned %v", cancelled)
	}
}

// Two janetcode processes share one token file and notice the same expiry
// together. Each has a store of its own, so nothing in memory stops the
// second from spending the refresh token the first already spent.
func TestTwoProcessesSpendTheRefreshTokenOnce(t *testing.T) {
	second := make(chan struct{})
	as := &rotatingServer{refresh: "refresh-0", onRefresh: func(n int) {
		if n > 1 {
			close(second)
			return
		}
		// Hold the first refresh open long enough for the other process
		// to arrive if it is going to.
		select {
		case <-second:
		case <-time.After(300 * time.Millisecond):
		}
	}}
	srv := httptest.NewServer(as)
	defer srv.Close()
	path, server := expiredLogin(t, srv.URL)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, _, err := (&TokenStore{Path: path}).Bearer(context.Background(), srv.Client(), "s", server, false)
			if err != nil || tok != "access-1" {
				t.Errorf("token = %q err = %v", tok, err)
			}
		}()
	}
	wg.Wait()
	if as.calls != 1 {
		t.Errorf("the token endpoint was called %d times, want once", as.calls)
	}
}
