package mcptool

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/mcp"
	"github.com/xmonader/janetcode/internal/tool"
)

// slowFirstStart is a server that holds its first initialize until finish
// is closed (or its caller has gone) and answers later ones at once.
func slowFirstStart(t *testing.T) (url string, inHandshake, finish chan struct{}) {
	inHandshake, finish = make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	return remoteServer(t, func(r *http.Request) {
		if n.Add(1) == 1 {
			close(inHandshake)
			select {
			case <-finish:
			case <-r.Context().Done():
			}
		}
	}).URL, inHandshake, finish
}

func startResult(t *testing.T, what string, ch chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		t.Fatalf("onDone of %s was never called", what)
		return nil
	}
}

// /mcp reconnect on a server that was still starting stopped that start
// and was then refused, because the server was still marked as starting:
// it ended up neither running nor starting, with nothing said.
func TestReconnectDuringAStartReplacesIt(t *testing.T) {
	url, inHandshake, finish := slowFirstStart(t)
	m := &Manager{Options: mcp.Options{Version: "test", HandshakeTimeout: 60 * time.Second}, Registry: tool.NewRegistry()}
	defer m.Close()
	first, second := make(chan error, 1), make(chan error, 1)
	m.Start(context.Background(), "s", mcp.ServerConfig{URL: url}, func(_ string, _ *mcp.Client, err error) { first <- err })
	<-inHandshake
	if !m.Reconnect("s", func(_ string, _ *mcp.Client, err error) { second <- err }) {
		close(finish)
		_, up := m.Client("s")
		t.Fatalf("Reconnect refused a server that was starting; running = %v", up)
	}
	close(finish)
	if err := startResult(t, "the reconnect", second); err != nil {
		t.Fatalf("the reconnect: %v", err)
	}
	if err := startResult(t, "the replaced start", first); !errors.Is(err, ErrStopped) {
		t.Fatalf("the replaced start: err = %v, want ErrStopped", err)
	}
	if _, ok := m.Client("s"); !ok {
		t.Fatalf("the server is not running: %+v", m.Status())
	}
	if st, _ := statusOf(m, "s"); st.Err != nil || st.Starting {
		t.Fatalf("status = %+v, want a running server", st)
	}
}

// StartAll waits for every onDone, so a server stopped while it was
// starting has to answer too.
func TestStartAllReturnsWhenAServerIsStoppedWhileStarting(t *testing.T) {
	url, inHandshake, finish := slowFirstStart(t)
	m := &Manager{Options: mcp.Options{Version: "test", HandshakeTimeout: 60 * time.Second}, Registry: tool.NewRegistry()}
	defer m.Close()
	done := make(chan error, 1)
	go func() {
		var got error
		m.StartAll(context.Background(), map[string]mcp.ServerConfig{"s": {URL: url}}, func(_ string, _ *mcp.Client, err error) { got = err })
		done <- got
	}()
	<-inHandshake
	m.Stop("s")
	close(finish)
	if err := startResult(t, "StartAll", done); !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	if st, ok := statusOf(m, "s"); ok {
		t.Fatalf("a stopped server is still listed: %+v", st)
	}
}
