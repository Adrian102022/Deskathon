package web

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubProxyResolver struct {
	mu      sync.Mutex
	records map[string][]netip.Addr
}

func (r *stubProxyResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ips, ok := r.records[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return ips, nil
}

func TestEgressProxy_PolicySSRFAndPinnedAntiRebindingDial(t *testing.T) {
	res := &stubProxyResolver{
		records: map[string][]netip.Addr{
			"www.gob.mx":  {netip.MustParseAddr("187.188.10.20")},
			"evil.gob.mx": {netip.MustParseAddr("169.254.169.254")},
			"loop.gob.mx": {netip.MustParseAddr("127.0.0.1")},
		},
	}

	policy, err := NewDomainPolicy(PolicyConfig{
		AllowedDomains: []string{"gob.mx"},
		Resolver:       res,
	})
	if err != nil {
		t.Fatalf("NewDomainPolicy: %v", err)
	}

	var (
		dialMu      sync.Mutex
		dialedAddrs []string
	)
	proxy, err := NewEgressProxy(EgressProxyConfig{
		Policy: policy,
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialMu.Lock()
			dialedAddrs = append(dialedAddrs, addr)
			dialMu.Unlock()
			// Return an in-memory pipe simulating upstream echo server (zero external network).
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				_, _ = io.Copy(c2, c2)
			}()
			return c1, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEgressProxy: %v", err)
	}

	ts := httptest.NewServer(proxy)
	defer ts.Close()

	// 1. /healthz returns 200 OK.
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// 2. Plain HTTP proxy request must be blocked with 403.
	rawConnect := func(reqLine string) (int, net.Conn) {
		t.Helper()
		conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("dial proxy: %v", err)
		}
		_, _ = conn.Write([]byte(reqLine + "\r\nHost: proxy\r\n\r\n"))
		br := bufio.NewReader(conn)
		statusLine, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			t.Fatalf("read status: %v", err)
		}
		// Drain headers.
		for {
			line, err := br.ReadString('\n')
			if err != nil || line == "\r\n" {
				break
			}
		}
		var code int
		for _, tok := range strings.Fields(statusLine) {
			if len(tok) == 3 && tok[0] >= '1' && tok[0] <= '5' {
				code = int(tok[0]-'0')*100 + int(tok[1]-'0')*10 + int(tok[2]-'0')
				break
			}
		}
		return code, conn
	}

	blockedCases := []struct {
		name string
		line string
	}{
		{"plain HTTP GET", "GET http://www.gob.mx/pasaporte HTTP/1.1"},
		{"disallowed port 80", "CONNECT www.gob.mx:80 HTTP/1.1"},
		{"disallowed domain", "CONNECT attacker.example.com:443 HTTP/1.1"},
		{"raw metadata IP", "CONNECT 169.254.169.254:443 HTTP/1.1"},
		{"raw loopback IP", "CONNECT 127.0.0.1:443 HTTP/1.1"},
		{"allowlisted subdomain resolving to metadata IP", "CONNECT evil.gob.mx:443 HTTP/1.1"},
		{"allowlisted subdomain resolving to loopback IP", "CONNECT loop.gob.mx:443 HTTP/1.1"},
	}
	for _, tc := range blockedCases {
		code, conn := rawConnect(tc.line)
		_ = conn.Close()
		if code != http.StatusForbidden {
			t.Errorf("%s: expected 403, got %d", tc.name, code)
		}
	}

	// 3. Valid allowlisted domain on 443 succeeds and dials ONLY the already-validated IP literal.
	code, conn := rawConnect("CONNECT www.gob.mx:443 HTTP/1.1")
	defer conn.Close()
	if code != http.StatusOK {
		t.Fatalf("expected 200 on allowed CONNECT, got %d", code)
	}
	_, _ = conn.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("tunnel echo failed: %q err=%v", string(buf), err)
	}

	dialMu.Lock()
	defer dialMu.Unlock()
	if len(dialedAddrs) != 1 || dialedAddrs[0] != "187.188.10.20:443" {
		t.Fatalf("expected single pinned IP dial to 187.188.10.20:443, got %v", dialedAddrs)
	}
}
