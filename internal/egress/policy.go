// Package egress implements restricted upstream HTTP transport. The policy
// controls Archway's own provider connections, not an upstream server's egress.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	Legacy    = "legacy"
	Hybrid    = "hybrid"
	LocalOnly = "local_only"
	CloudOnly = "cloud_only"
)

var ErrDenied = errors.New("provider network policy denied")

func Valid(mode string) bool {
	return mode == "" || mode == Legacy || mode == Hybrid || mode == LocalOnly || mode == CloudOnly
}
func Protected(mode string) bool { return mode != "" && mode != Legacy }

// Allows intersects independent restrictions. An empty/legacy policy never
// widens another restriction. Protected modes require explicit classification.
func Allows(mode, execution string) bool {
	switch mode {
	case "", Legacy:
		return true
	case Hybrid:
		return execution == "local" || execution == "cloud"
	case LocalOnly:
		return execution == "local"
	case CloudOnly:
		return execution == "cloud"
	default:
		return false
	}
}
func Endpoint(execution, base string) error {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return fmt.Errorf("%w: invalid endpoint", ErrDenied)
	}
	switch execution {
	case "local":
		ip, e := netip.ParseAddr(u.Hostname())
		if e != nil || ip.Zone() != "" || !ip.Unmap().IsLoopback() || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("%w: local requires numeric loopback endpoint", ErrDenied)
		}
	case "cloud":
		if u.Scheme != "https" {
			return fmt.Errorf("%w: cloud requires HTTPS", ErrDenied)
		}
		if ip, e := netip.ParseAddr(u.Hostname()); e == nil && !public(ip) {
			return fmt.Errorf("%w: non-public cloud address", ErrDenied)
		}
	default:
		return fmt.Errorf("%w: execution classification required", ErrDenied)
	}
	return nil
}

// Cloud egress accepts global unicast only, excluding IANA special-use ranges
// (including CGNAT, documentation, benchmarking and IPv6 translation ranges).
// This is not a substitute for a network firewall or a trusted DNS resolver.
var excluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func public(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, p := range excluded {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

type lookup func(context.Context, string) ([]netip.Addr, error)
type dial func(context.Context, string, string) (net.Conn, error)

func guardedDial(execution, expectedHost, expectedPort string, resolve lookup, connect dial) dial {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || !strings.EqualFold(host, expectedHost) || port != expectedPort {
			return nil, fmt.Errorf("%w: endpoint mismatch", ErrDenied)
		}
		var ips []netip.Addr
		if ip, e := netip.ParseAddr(host); e == nil {
			ips = []netip.Addr{ip}
		} else {
			if execution != "cloud" {
				return nil, ErrDenied
			}
			ips, err = resolve(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("provider DNS lookup failed")
			}
		}
		if len(ips) == 0 || len(ips) > 64 {
			return nil, fmt.Errorf("%w: invalid DNS answer", ErrDenied)
		}
		// Reject the entire response if any address violates policy; never retry
		// by hostname after validation. The dial uses the exact checked IP.
		for _, ip := range ips {
			if ip.Zone() != "" || (execution == "local" && !ip.Unmap().IsLoopback()) || (execution == "cloud" && !public(ip)) {
				return nil, fmt.Errorf("%w: disallowed resolved address", ErrDenied)
			}
		}
		var last error
		for _, ip := range ips {
			c, e := connect(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if e == nil {
				return c, nil
			}
			last = e
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, fmt.Errorf("provider connection failed: %w", last)
	}
}

type boundTransport struct {
	base      *url.URL
	execution string
	transport *http.Transport
}

func (b *boundTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || req.URL.Scheme != b.base.Scheme || !strings.EqualFold(req.URL.Host, b.base.Host) || req.URL.User != nil || req.Host != "" && !strings.EqualFold(req.Host, b.base.Host) {
		return nil, ErrDenied
	}
	return b.transport.RoundTrip(req)
}

// Client is bound to one configured origin. No proxy, redirects, custom TLS
// dialer or insecure TLS. Standard TLS verifies the original DNS hostname.
func Client(execution, base string) (*http.Client, error) {
	if err := Endpoint(execution, base); err != nil {
		return nil, err
	}
	u, _ := url.Parse(base)
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	tr := &http.Transport{
		DialContext: guardedDial(execution, u.Hostname(), port, func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}, (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext),
		ForceAttemptHTTP2: true, MaxIdleConns: 16, MaxIdleConnsPerHost: 4, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second, ExpectContinueTimeout: time.Second,
	}
	return &http.Client{Transport: &boundTransport{base: u, execution: execution, transport: tr}, CheckRedirect: func(*http.Request, []*http.Request) error { return ErrDenied }}, nil
}
