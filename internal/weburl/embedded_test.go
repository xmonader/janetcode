package weburl

import (
	"net"
	"testing"
)

// An IPv6 address that carries an IPv4 one leads where that one does, on a
// network with a NAT64 or 6to4 gateway.
func TestPrivateIPLooksInsideIPv6(t *testing.T) {
	for _, s := range []string{
		"64:ff9b::7f00:1",    // NAT64 of 127.0.0.1
		"64:ff9b::a9fe:a9fe", // NAT64 of 169.254.169.254
		"64:ff9b:1::1",       // the NAT64 prefix for local use
		"2002:7f00:1::1",     // 6to4 of 127.0.0.1
		"2002:c0a8:101::1",   // 6to4 of 192.168.1.1
		"::7f00:1",           // the old IPv4-compatible form
		"::ffff:10.0.0.1",
	} {
		if PrivateIP(net.ParseIP(s)) == "" {
			t.Errorf("%s was taken for a public address", s)
		}
	}
	for _, s := range []string{"64:ff9b::808:808", "2002:808:808::1", "2606:4700:4700::1111", "8.8.8.8"} {
		if why := PrivateIP(net.ParseIP(s)); why != "" {
			t.Errorf("%s: %s, want public", s, why)
		}
	}
}
