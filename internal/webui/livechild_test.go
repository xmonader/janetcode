package webui

import (
	"context"
	"testing"
)

// A child's notification link goes through the front and carries no
// credential, and a child hands out no guest links.
func TestChildNotificationLinkCarriesNoCredential(t *testing.T) {
	s := newServer(context.Background(), Options{Addr: "127.0.0.1:1", Child: &Child{token: "child-token", linkBase: "http://127.0.0.1:8787/s/2"}})
	if got := s.notifyLink(true); got != "http://127.0.0.1:8787/s/2/?approve=1" {
		t.Errorf("link = %q", got)
	}
	if _, _, err := s.createGuestLink(); err == nil {
		t.Error("a child offers guest links")
	}
}
