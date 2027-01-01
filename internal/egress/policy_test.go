package egress

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
)

func TestAddressPolicy(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.100.100.200", "0.0.0.0", "::", "::ffff:127.0.0.1", "fd00::1", "fe80::1", "224.0.0.1", "192.0.2.1", "198.18.0.1", "64:ff9b::a00:1", "2002:a00:1::", "2001:db8::1"} {
		if public(netip.MustParseAddr(s)) {
			t.Errorf("admitted %s", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !public(netip.MustParseAddr(s)) {
			t.Errorf("rejected public %s", s)
		}
	}
	for _, b := range []string{"http://localhost:1234", "http://192.168.1.2", "http://127.0.0.1@evil.test", "https://example.test"} {
		if Endpoint("local", b) == nil {
			t.Errorf("admitted local %s", b)
		}
	}
	for _, b := range []string{"http://example.test", "https://127.0.0.1", "https://169.254.169.254", "https://[::ffff:10.1.2.3]"} {
		if Endpoint("cloud", b) == nil {
			t.Errorf("admitted cloud %s", b)
		}
	}
}
func TestDNSPinningRejectsMixedAnswers(t *testing.T) {
	calls := 0
	connect := func(_ context.Context, _, address string) (net.Conn, error) {
		calls++
		if address != "1.1.1.1:443" {
			t.Errorf("dial not pinned: %s", address)
		}
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
	resolver := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("127.0.0.1")}, nil
	}
	d := guardedDial("cloud", "example.test", "443", resolver, connect)
	if _, e := d(context.Background(), "tcp", "example.test:443"); !errors.Is(e, ErrDenied) || calls != 0 {
		t.Fatalf("%v, %d", e, calls)
	}
	d = guardedDial("cloud", "example.test", "443", func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}, connect)
	c, e := d(context.Background(), "tcp", "example.test:443")
	if e != nil || calls != 1 {
		t.Fatalf("%v %d", e, calls)
	}
	c.Close()
	if _, e := d(context.Background(), "tcp", "other.test:443"); !errors.Is(e, ErrDenied) {
		t.Fatal("origin mismatch admitted")
	}
}
func TestLocalClientNoProxyOrRedirect(t *testing.T) {
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); http.Redirect(w, r, "/second", 307) }))
	defer s.Close()
	c, e := Client("local", s.URL)
	if e != nil {
		t.Fatal(e)
	}
	if c.Transport.(*boundTransport).transport.Proxy != nil {
		t.Fatal("proxy enabled")
	}
	resp, e := c.Get(s.URL)
	if resp != nil {
		resp.Body.Close()
	}
	if !errors.Is(e, ErrDenied) || hits.Load() != 1 {
		t.Fatalf("redirect %v hits %d", e, hits.Load())
	}
}
