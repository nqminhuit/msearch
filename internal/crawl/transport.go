package crawl

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

type safeDial struct {
	lookup   func(context.Context, string, string) ([]netip.Addr, error)
	dial     func(context.Context, string, string) (net.Conn, error)
	loopback netip.AddrPort // private test seam; production always leaves it invalid
	// Additional private test pins; production leaves it empty.
	extraLoopbacks []netip.AddrPort
	hosts          map[string]bool
}

func (d safeDial) hostPermitted(dst destination) bool {
	host, port, ok := canonicalAuthority(dst.url)
	if !ok {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err != nil || d.permittedIP(ip, port)
}

func (d safeDial) permittedIP(ip netip.Addr, port string) bool {
	return d.pinned(ip, port) || publicIP(ip)
}

func (d safeDial) pinned(ip netip.Addr, port string) bool {
	match := func(pin netip.AddrPort) bool {
		return pin.IsValid() && ip == pin.Addr() && port == strconv.Itoa(int(pin.Port()))
	}
	return match(d.loopback) || slices.ContainsFunc(d.extraLoopbacks, match)
}

func (d safeDial) connect(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || network != "tcp" || !d.hosts[addr] {
		return nil, ErrDestination
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		// A fully qualified lookup avoids resolver search-path expansion.
		ips, err = d.lookup(ctx, "ip", host+".")
		if err != nil {
			return nil, fmt.Errorf("crawl: resolve approved hostname: %w", err)
		}
	}
	if len(ips) == 0 {
		return nil, ErrDestination
	}
	// Reject the entire answer if even one address is unsafe. A test-only
	// literal loopback pin must never admit a DNS result.
	literal, _ := netip.ParseAddr(host)
	for _, ip := range ips {
		if !publicIP(ip) && !(ip == literal && d.permittedIP(ip, port)) {
			return nil, ErrDestination
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Exactly one chosen, validated literal. No second DNS resolution, no
	// alternate-address fallback. net/http still verifies TLS against the
	// original URL hostname, not this dial address.
	return d.dial(ctx, "tcp", net.JoinHostPort(ips[0].Unmap().String(), port))
}

var (
	globalV6 = netip.MustParsePrefix("2000::/3")
	reserved = prefixes(
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"168.63.129.16/32", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3",
		"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
	)
)

func prefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, cidr := range cidrs {
		out = append(out, netip.MustParsePrefix(cidr))
	}
	return out
}

func publicIP(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !globalV6.Contains(ip) {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func transport(d safeDial) *http.Transport {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	return &http.Transport{
		DialContext:            d.connect,
		Protocols:              protocols,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		MaxConnsPerHost:        1,
		MaxResponseHeaderBytes: 64 << 10,
		DisableCompression:     true,
		// A fresh HTTP/1 connection per admitted attempt. This deliberately
		// forgoes reuse to avoid the transport's reused-connection retries.
		DisableKeepAlives: true,
		// Proxy is nil: never read the environment proxy configuration.
	}
}

const (
	maxHTML = 2 << 20
	maxXML  = 50 << 20
)

var ErrResponse = errors.New("crawl: unacceptable HTTP response")

func readBody(resp *http.Response, limit int64, types []string) ([]byte, error) {
	if types != nil {
		v := resp.Header.Values("Content-Type")
		if len(v) != 1 {
			return nil, fmt.Errorf("%w: missing or ambiguous content type", ErrResponse)
		}
		media, _, err := mime.ParseMediaType(v[0])
		allowed := false
		for _, t := range types {
			allowed = allowed || media == t
		}
		if err != nil || !allowed {
			return nil, fmt.Errorf("%w: unexpected content type", ErrResponse)
		}
	}
	if resp.ContentLength < 0 && (len(resp.TransferEncoding) != 1 || resp.TransferEncoding[0] != "chunked") {
		return nil, fmt.Errorf("%w: body has no verifiable framing", ErrResponse)
	}
	enc := resp.Header.Values("Content-Encoding")
	if len(enc) > 1 {
		return nil, fmt.Errorf("%w: ambiguous encoding", ErrResponse)
	}
	coding := "identity"
	if len(enc) == 1 {
		coding = strings.ToLower(strings.TrimSpace(enc[0]))
	}
	// Also bound wire bytes to constrain gzip metadata and empty members.
	wireMax := limit + (64 << 10)
	if resp.ContentLength > wireMax || coding == "identity" && resp.ContentLength > limit {
		return nil, fmt.Errorf("%w: body too large", ErrResponse)
	}
	wire := &io.LimitedReader{R: resp.Body, N: wireMax + 1}
	var decoded io.Reader = wire
	switch coding {
	case "gzip":
		zr, err := gzip.NewReader(wire)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid gzip: %w", ErrResponse, err)
		}
		defer zr.Close()
		decoded = zr
	case "identity":
	default:
		return nil, fmt.Errorf("%w: unsupported encoding", ErrResponse)
	}
	b, err := io.ReadAll(io.LimitReader(decoded, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: incomplete or corrupt body: %w", ErrResponse, err)
	}
	if int64(len(b)) > limit || wire.N == 0 {
		return nil, fmt.Errorf("%w: body too large", ErrResponse)
	}
	return b, nil
}
