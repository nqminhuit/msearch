package crawl

import (
	"bufio"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCanonicalDestinationAndApprovedPathsWithoutNetwork(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	f, err := NewFetcher(t.Context(), s, "not-started", Config{UserAgent: testAgent, Origins: []Origin{
		{URL: "https://EXAMPLE.invalid.:443", Paths: []string{"/reviewed/", "/index.xml"}},
		{URL: "http://[2606:4700::123]:8080", Paths: []string{"/exact"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for in, want := range map[string]string{
		"https://Example.invalid.:443/reviewed/x?q=1&a=+": "https://example.invalid/reviewed/x?q=1&a=+",
		"https://example.invalid/reviewed/%C4%90%C3%AA?":  "https://example.invalid/reviewed/%C4%90%C3%AA?",
		"https://example.invalid/index.xml":               "https://example.invalid/index.xml",
		"http://[2606:4700:0:0::123]:8080/exact":          "http://[2606:4700::123]:8080/exact",
	} {
		d, err := f.contentTarget(in, nil)
		if err != nil || d.url.String() != want {
			t.Errorf("%s: %+v, %v; want %s", in, d, err, want)
		}
	}
	for _, in := range []string{
		"ftp://example.invalid/reviewed/x", "https://user@example.invalid/reviewed/x", "https://example.invalid@other.invalid/reviewed/x",
		"https://example.invalid:0443/reviewed/x", "https://example.invalid:444/reviewed/x", "https://example.invalid:/reviewed/x",
		"https://example.invalid.evil.invalid/reviewed/x", "https://example.invalid/index.xml/extra", "https://example.invalid/reviewedness/x",
		"https://example.invalid/reviewed/../secret", "https://example.invalid/reviewed/%2e%2E/secret", "https://example.invalid/reviewed/..;a/secret",
		"https://example.invalid/reviewed/%252e%252e/secret", "https://example.invalid/reviewed/%2fsecret", "https://example.invalid/reviewed//secret",
		"https://example.invalid/reviewed/%FFsecret", "https://example.invalid/reviewed/%00secret", "https://example.invalid/reviewed/%5Csecret",
		"https://example.invalid/reviewed/\\secret", "https://example.invalid/reviewed/x?z=%0d%0a", "https://example.invalid/reviewed/x?z=%2",
		"https://example.invalid/reviewed/x#fragment", "https://example.invalid/reviewed/space here", "https://example.invalid/robots.txt",
		"http://[2606:4700::123%25lo]:8080/exact", "http://127.0.0.1/exact", "http://127.1/exact", "http://2130706433/exact",
	} {
		if _, err := f.contentTarget(in, nil); !errors.Is(err, ErrDestination) {
			t.Errorf("approved invalid target %q: %v", in, err)
		}
	}
	pinned, err := NewFetcher(t.Context(), s, "run", Config{UserAgent: testAgent, Origins: []Origin{{URL: "http://127.0.0.1:49801", Paths: []string{"/"}}}})
	if pinned != nil {
		pinned.Close()
	}
	if !errors.Is(err, ErrDestination) {
		t.Fatalf("expected production constructor to reject loopback, got %v", err)
	}
}

func TestPublicIPClassifierAndExactDialWithoutNetwork(t *testing.T) {
	for _, addr := range []string{
		"0.0.0.0", "127.1.2.3", "10.1.2.3", "100.100.100.200", "169.254.169.254", "168.63.129.16", "172.16.1.2", "192.168.1.2",
		"192.0.0.192", "192.0.2.1", "198.19.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "fe80::1", "fe80::1%lo", "fec0::1", "fd00:ec2::254", "ff01::1", "64:ff9b::a9fe:a9fe",
		"2001::1", "2001:db8::1", "2002:7f00:0001::1", "3fff::1", "2606:4700::123%lo",
	} {
		if publicIP(netip.MustParseAddr(addr)) {
			t.Errorf("accepted special address %s", addr)
		}
	}
	for _, addr := range []string{"8.8.4.4", "::ffff:8.8.4.4", "2606:4700::1111"} {
		if !publicIP(netip.MustParseAddr(addr)) {
			t.Errorf("rejected public address %s", addr)
		}
	}
	var lookups int
	var dialed []string
	loopback := netip.MustParseAddrPort("127.0.0.1:40001")
	good := netip.MustParseAddr("8.8.4.4")
	another := netip.MustParseAddr("2606:4700::1111")
	var answer []netip.Addr
	fakeFailure := errors.New("offline dial failure")
	d := safeDial{
		lookup: func(_ context.Context, network, host string) ([]netip.Addr, error) {
			lookups++
			if network != "ip" || host != "fixture.invalid." {
				t.Errorf("lookup #%d: %s %q", lookups, network, host)
			}
			return answer, nil
		},
		dial: func(_ context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" {
				t.Errorf("unexpected network %q", network)
			}
			dialed = append(dialed, addr)
			return nil, fakeFailure
		},
		loopback: loopback,
		hosts: map[string]bool{
			"fixture.invalid:40001": true, loopback.String(): true, "127.0.0.1:40002": true,
		},
	}
	for _, answer = range [][]netip.Addr{{loopback.Addr(), good}, {good, loopback.Addr()}, nil} {
		if _, err := d.connect(t.Context(), "tcp", "fixture.invalid:40001"); !errors.Is(err, ErrDestination) || len(dialed) != 0 {
			t.Fatalf("unsafe DNS answer reached dial: %v, %v", err, dialed)
		}
	}
	answer = []netip.Addr{good, another}
	if _, err := d.connect(t.Context(), "tcp", "fixture.invalid:40001"); !errors.Is(err, fakeFailure) || strings.Join(dialed, " ") != "8.8.4.4:40001" {
		t.Fatalf("did not dial exactly one validated literal: %v, %v", err, dialed)
	}
	answer = []netip.Addr{loopback.Addr()} // DNS changed between attempts
	if _, err := d.connect(t.Context(), "tcp", "fixture.invalid:40001"); !errors.Is(err, ErrDestination) || len(dialed) != 1 {
		t.Fatalf("later unsafe address wasn't rechecked: %v, %v", err, dialed)
	}
	if _, err := d.connect(t.Context(), "tcp", "127.0.0.1:40002"); !errors.Is(err, ErrDestination) || len(dialed) != 1 {
		t.Fatalf("test pin permitted different port: %v, %v", err, dialed)
	}
	if _, err := d.connect(t.Context(), "tcp", loopback.String()); !errors.Is(err, fakeFailure) || len(dialed) != 2 || dialed[1] != loopback.String() {
		t.Fatalf("exact test pin not used: %v, %v", err, dialed)
	}
	if lookups != 5 {
		t.Fatalf("lookups=%d", lookups)
	}
}

func TestCrossOriginRedirectNeedsPolicyForEachOriginWithMockedTransport(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	clock := &fetchTestClock{time: time.Now().UTC().Truncate(time.Second)}
	cfg := Config{UserAgent: testAgent, Origins: []Origin{
		{URL: "http://a.invalid", Paths: []string{"/approved/"}},
		{URL: "http://b.invalid:8080", Paths: []string{"/approved/"}},
	}}
	f := testFetcher(t, s, "run", cfg, fetchOptions{now: clock.now, wait: clock.wait, jitter: func() time.Duration { return 0 }})
	requests := make(chan string, 8)
	d := f.dial
	d.lookup = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.4.4")}, nil
	}
	d.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		if addr != "8.8.4.4:80" && addr != "8.8.4.4:8080" {
			return nil, fmt.Errorf("unexpected fake destination %q", addr)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			r, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				t.Error(err)
				return
			}
			requests <- r.Host + r.URL.Path
			if r.URL.Path == "/robots.txt" {
				body := "User-agent: *\nAllow: /\n"
				if r.Host == "b.invalid:8080" {
					body = "User-agent: *\nDisallow: /approved/\n"
				}
				_, _ = fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
				return
			}
			_, _ = fmt.Fprint(server, "HTTP/1.1 302 Found\r\nLocation: http://b.invalid:8080/approved/destination\r\nContent-Length: 0\r\n\r\n")
		}()
		return client, nil
	}
	f.transport = transport(d)
	if _, err := fetchHTML(t, f, "http://a.invalid/approved/start"); !errors.Is(err, ErrRobotsDisallowed) {
		t.Fatalf("redirect escaped robots check: %v", err)
	}
	var got []string
	for len(requests) != 0 {
		got = append(got, <-requests)
	}
	if strings.Join(got, " ") != "a.invalid/robots.txt a.invalid/approved/start b.invalid:8080/robots.txt" {
		t.Fatalf("unexpected wire requests: %v", got)
	}
}

func TestLoopbackPinDoesNotDisableTLSVerification(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("untrusted certificate should prevent HTTP")
	}))
	defer srv.Close()
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	opt := fetchOptions{loopback: netip.MustParseAddrPort(srv.Listener.Addr().String()), now: time.Now}
	cfg := Config{UserAgent: testAgent, Origins: []Origin{{URL: srv.URL, Paths: []string{"/approved/"}}}}
	f := testFetcher(t, s, "run", cfg, opt)
	if _, err := fetchHTML(t, f, srv.URL+"/approved/hymn"); !errors.Is(err, ErrRobotsUnavailable) || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("expected TLS certificate rejection, got %v", err)
	}
}

func TestTLSChecksOriginalHostnameAfterDialingValidatedIP(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("hostname mismatch should prevent HTTP")
	}))
	defer srv.Close()
	pin := netip.MustParseAddrPort(srv.Listener.Addr().String())
	s := testStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	origin := fmt.Sprintf("https://wrong-host.invalid:%d", pin.Port())
	cfg := Config{UserAgent: testAgent, Origins: []Origin{{URL: origin, Paths: []string{"/approved/"}}}}
	f := testFetcher(t, s, "run", cfg, fetchOptions{now: time.Now})
	d := f.dial
	d.lookup = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.4.4")}, nil
	}
	d.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if want := fmt.Sprintf("8.8.4.4:%d", pin.Port()); addr != want {
			return nil, fmt.Errorf("unexpected fake address %q; want %q", addr, want)
		}
		// The fake dialer only opens the exact local test listener.
		return (&net.Dialer{}).DialContext(ctx, network, pin.String())
	}
	f.transport = transport(d)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	f.transport.TLSClientConfig.RootCAs = roots
	_, err := fetchHTML(t, f, origin+"/approved/hymn")
	var hostnameError x509.HostnameError
	if !errors.As(err, &hostnameError) || hostnameError.Host != "wrong-host.invalid" {
		t.Fatalf("TLS did not verify original hostname: %v", err)
	}
}
