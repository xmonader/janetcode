// Package weburl holds the web-access rules that do not need the tool
// machinery: URLs the agent is asked to fetch are normalized (GitHub blob
// links rewritten to raw content) and vetted (private-network targets
// recognised, the hosts the user named remembered), and the search
// backend's configuration is validated.
package weburl

import (
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// Normalize rewrites URLs that would fetch something other than what
// they appear to. A GitHub blob page is 300 KB of application shell around
// the file; raw.githubusercontent.com is the file. The rewrite happens
// before the permission check so that the host the user approves, and any
// rule they save, is the host actually contacted.
func Normalize(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return raw, false
	}
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return raw, false
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) < 5 {
		return raw, false
	}
	if parts[2] != "blob" && parts[2] != "raw" {
		return raw, false
	}
	rest := strings.Join(append(parts[:2], parts[3:]...), "/")
	out := &url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + rest}
	return out.String(), true
}

// Set remembers the hosts the user named in their own messages. A
// fetch of a private-network address is refused unless the user asked for
// that host: an agent reaching 169.254.169.254 or a service on localhost
// off its own bat is reading something the user never offered it, and on
// a cloud instance that is the credentials endpoint.
type Set struct {
	mu    sync.Mutex
	hosts map[string]bool
}

// urlInText stops at "]" so a markdown link or a bracketed URL ends where
// it should, but a bracketed IPv6 host is let through whole: without it
// "http://[::1]:8080/" was cut at the bracket and never remembered.
var urlInText = regexp.MustCompile(`(?i)\bhttps?://(?:\[[0-9a-z:.%-]+\][^\s<>"'` + "`" + `)\]]*|[^\s<>"'` + "`" + `)\]]+)`)

// Note records every host named in text.
func (s *Set) Note(text string) {
	if s == nil || text == "" {
		return
	}
	for _, m := range urlInText.FindAllString(text, -1) {
		// Punctuation that ends the sentence or the list item the URL sits
		// in is not part of it: "on http://10.0.0.7:8080." names port 8080,
		// and keeping the dot remembers a host no fetch will ever match.
		m = strings.TrimRight(m, ".,;:!?")
		u, err := url.Parse(m)
		if err != nil || u.Host == "" {
			continue
		}
		s.mu.Lock()
		if s.hosts == nil {
			s.hosts = map[string]bool{}
		}
		s.hosts[strings.ToLower(u.Host)] = true
		s.mu.Unlock()
	}
}

// Has reports whether the user named this host (with or without its port).
func (s *Set) Has(host string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	host = strings.ToLower(host)
	if s.hosts[host] {
		return true
	}
	name, port := splitHost(host)
	for known := range s.hosts {
		if kn, kp := splitHost(known); kn == name && (kp == "" || port == "") {
			return true
		}
	}
	return false
}

// splitHost is net.SplitHostPort that also takes a host with no port,
// bracketed IPv6 literal included: "[::1]" and "[::1]:80" are both "::1".
func splitHost(h string) (name, port string) {
	if n, p, err := net.SplitHostPort(h); err == nil {
		return n, p
	}
	return strings.TrimSuffix(strings.TrimPrefix(h, "["), "]"), ""
}

// cgnat is 100.64.0.0/10, the shared address space (RFC 6598).
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// privateName lists hostnames that always mean this machine or this
// network, whatever they resolve to.
var privateName = map[string]bool{
	"localhost": true, "localhost.localdomain": true,
	"metadata.google.internal": true,
}

// PrivateTarget reports why a URL points inside the local machine or
// network, or "" when it does not. Only literal addresses and names that
// can mean nothing else are judged: a name that resolves to a private
// address is caught where the connection is made (PrivateIP, applied by
// the fetch tool's dialer), since judging it here would lose the race
// with DNS.
func PrivateTarget(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if privateName[host] || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return host + " is this machine or this network"
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	if why := PrivateIP(ip); why != "" {
		return host + " is " + why
	}
	return ""
}

// IPv6 ranges whose addresses carry an IPv4 one.
var (
	nat64      = cidr("64:ff9b::/96")
	nat64Local = cidr("64:ff9b:1::/48")
	sixToFour  = cidr("2002::/16")
	v4Compat   = cidr("::/96")
)

func cidr(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// embeddedIPv4 is the IPv4 address that a NAT64, 6to4 or IPv4-compatible
// IPv6 address leads to, or nil. A gateway for one of these on the network
// makes [64:ff9b::7f00:1] another way to write 127.0.0.1.
func embeddedIPv4(ip net.IP) net.IP {
	b := ip.To16()
	if b == nil || ip.To4() != nil || ip.IsLoopback() || ip.IsUnspecified() {
		return nil
	}
	switch {
	case nat64.Contains(ip), v4Compat.Contains(ip):
		return net.IPv4(b[12], b[13], b[14], b[15])
	case sixToFour.Contains(ip):
		return net.IPv4(b[2], b[3], b[4], b[5])
	}
	return nil
}

// PrivateIP reports what kind of non-public address ip is ("the loopback
// address", ...), or "" for a public one.
func PrivateIP(ip net.IP) string {
	if v4 := embeddedIPv4(ip); v4 != nil {
		ip = v4
	}
	switch {
	case nat64Local.Contains(ip):
		return "an address of this network's own NAT64 gateway"
	case ip.IsLoopback():
		return "the loopback address"
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast():
		return "a link-local address (on a cloud instance this is the credentials endpoint)"
	case ip.IsPrivate():
		return "a private network address"
	case cgnat.Contains(ip):
		// 100.64/10 is not "private" by net's definition, but nothing on
		// it is the public internet: it is the carrier's own network, and
		// on several clouds it is where internal services live.
		return "a carrier-internal address"
	case ip.IsUnspecified():
		return "the unspecified address"
	}
	return ""
}
