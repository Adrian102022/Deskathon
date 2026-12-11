package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	defaultEgressDialTimeout = 10 * time.Second
	defaultEgressIdleTimeout = 60 * time.Second
)

// EgressProxyConfig configures the standalone SSRF-safe HTTPS CONNECT egress proxy.
type EgressProxyConfig struct {
	Policy      *DomainPolicy
	DialTimeout time.Duration
	IdleTimeout time.Duration
	// Dial overrides TCP dialing to the already-validated IP:port (used by unit tests).
	Dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	Logger *slog.Logger
}

// EgressProxy is an independent HTTP CONNECT proxy enforcing backend DomainPolicy allowlists,
// HTTPS-only port 443, DNS validation, private/metadata IP blocking, and anti-DNS-rebinding
// pinned-IP dialing for isolated Browser Worker containers on internal Docker networks.
type EgressProxy struct {
	policy      *DomainPolicy
	dialTimeout time.Duration
	idleTimeout time.Duration
	dial        func(ctx context.Context, network, addr string) (net.Conn, error)
	logger      *slog.Logger
}

// NewEgressProxy constructs a hardened EgressProxy.
func NewEgressProxy(cfg EgressProxyConfig) (*EgressProxy, error) {
	if cfg.Policy == nil {
		return nil, errors.New("web: DomainPolicy es obligatoria para EgressProxy")
	}
	dialTimeout := cfg.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultEgressDialTimeout
	}
	idleTimeout := cfg.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultEgressIdleTimeout
	}
	dialFn := cfg.Dial
	if dialFn == nil {
		d := &net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}
		dialFn = d.DialContext
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &EgressProxy{
		policy:      cfg.Policy,
		dialTimeout: dialTimeout,
		idleTimeout: idleTimeout,
		dial:        dialFn,
		logger:      logger,
	}, nil
}

// ServeHTTP handles /healthz and HTTPS CONNECT tunnels while denying plain HTTP proxying.
func (p *EgressProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/healthz" && r.URL.Host == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":              true,
			"allowed_domains": p.policy.AllowedDomains(),
		})
		return
	}

	if r.Method != http.MethodConnect {
		p.logger.Warn("egress_plain_http_blocked", slog.String("method", r.Method), slog.String("host", r.Host))
		http.Error(w, "Plain HTTP egress forbidden; HTTPS CONNECT only.", http.StatusForbidden)
		return
	}

	p.handleConnect(w, r)
}

func (p *EgressProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(r.Host))
	if err != nil || host == "" || port == "" {
		http.Error(w, "Invalid CONNECT target.", http.StatusBadRequest)
		return
	}

	if !p.policy.allowedPorts[port] {
		p.logger.Warn("egress_port_blocked", slog.String("host", host), slog.String("port", port))
		http.Error(w, "Port not allowed.", http.StatusForbidden)
		return
	}

	normHost, err := NormalizeDomain(host)
	if err != nil {
		p.logger.Warn("egress_host_invalid", slog.String("host", host), slog.String("error", err.Error()))
		http.Error(w, "Host blocked by egress policy.", http.StatusForbidden)
		return
	}
	if !p.policy.IsDomainAllowed(normHost) {
		p.logger.Warn("egress_domain_blocked", slog.String("host", normHost))
		http.Error(w, "Domain not in allowlist.", http.StatusForbidden)
		return
	}

	dialCtx, cancel := context.WithTimeout(r.Context(), p.dialTimeout)
	defer cancel()

	ips, err := p.policy.resolveAndValidateHost(dialCtx, normHost)
	if err != nil {
		p.logger.Warn("egress_dns_blocked", slog.String("host", normHost), slog.String("error", err.Error()))
		if errors.Is(err, ErrPrivateIPBlocked) {
			http.Error(w, "Resolved IP blocked by SSRF policy.", http.StatusForbidden)
			return
		}
		http.Error(w, "DNS resolution failed.", http.StatusBadGateway)
		return
	}

	// Anti-DNS-rebinding: dial ONLY the already-validated IP literal, never re-resolving hostname.
	var upstream net.Conn
	var lastErr error
	for _, ip := range ips {
		targetAddr := net.JoinHostPort(ip.String(), port)
		conn, dialErr := p.dial(dialCtx, "tcp", targetAddr)
		if dialErr == nil {
			upstream = conn
			break
		}
		lastErr = dialErr
	}
	if upstream == nil {
		p.logger.Warn("egress_upstream_dial_failed", slog.String("host", normHost), slog.Any("error", lastErr))
		http.Error(w, "Upstream connection failed.", http.StatusBadGateway)
		return
	}
	defer upstream.Close()

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Hijacking not supported.", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hijacker.Hijack()
	if err != nil {
		p.logger.Warn("egress_hijack_failed", slog.String("error", err.Error()))
		return
	}
	defer clientConn.Close()

	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}

	_ = clientConn.SetDeadline(time.Now().Add(p.idleTimeout))
	_ = upstream.SetDeadline(time.Now().Add(p.idleTimeout))

	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
			_, _ = io.Copy(upstream, clientBuf.Reader)
			return
		}
		_, _ = io.Copy(upstream, clientConn)
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		_, _ = io.Copy(clientConn, upstream)
	}()

	<-done
}
