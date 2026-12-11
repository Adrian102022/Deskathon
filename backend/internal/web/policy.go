package web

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
	"unicode"
)

const (
	// MaxURLLength limits input URL length to mitigate parser abuse and oversized payloads.
	MaxURLLength = 500
	// MaxRedirects limits HTTP redirect chains; every hop is re-validated against DomainPolicy and SSRFGuard.
	MaxRedirects = 5
	// DefaultDNSTimeout bounds DNS resolution latency per hop.
	DefaultDNSTimeout = 5 * time.Second
	// DefaultHTTPTimeout bounds outbound HTTP requests.
	DefaultHTTPTimeout = 15 * time.Second
)

// Sentinel errors for clear security classification and testing.
var (
	ErrInvalidURL        = errors.New("web: URL inválida")
	ErrSchemeNotAllowed  = errors.New("web: solo se permite el esquema HTTPS")
	ErrPortNotAllowed    = errors.New("web: puerto no autorizado")
	ErrDomainNotAllowed  = errors.New("web: dominio fuera de la lista permitida")
	ErrIDNNotAllowed     = errors.New("web: dominio internacionalizado o homógrafo no permitido")
	ErrPrivateIPBlocked  = errors.New("web: dirección IP privada, local o de metadatos bloqueada")
	ErrTooManyRedirects  = errors.New("web: se excedió el límite de redirecciones permitidas")
	ErrDNSResolutionFail = errors.New("web: error resolviendo DNS")
)

// Resolver abstracts DNS lookup so tests can inject malicious or rebinding DNS responses deterministically.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

type stdResolver struct{}

func (stdResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, network, host)
}

// PolicyConfig configures DomainPolicy and SSRFGuard.
type PolicyConfig struct {
	AllowedDomains []string
	AllowedPorts   []string
	MaxURLLength   int
	MaxRedirects   int
	DNSTimeout     time.Duration
	Resolver       Resolver
}

// DomainPolicy enforces HTTPS-only allowlisted domains, IDN/homograph rejection,
// port restrictions, DNS validation, DNS rebinding protection, and redirect re-validation.
// It is designed to be shared by Go HTTP clients and Playwright Browser Worker validation.
type DomainPolicy struct {
	allowedDomains []string
	allowedPorts   map[string]bool
	maxURLLength   int
	maxRedirects   int
	dnsTimeout     time.Duration
	resolver       Resolver
}

// NewDomainPolicy constructs a hardened DomainPolicy.
func NewDomainPolicy(cfg PolicyConfig) (*DomainPolicy, error) {
	if len(cfg.AllowedDomains) == 0 {
		return nil, errors.New("web: se requiere al menos un dominio permitido")
	}

	normalized := make([]string, 0, len(cfg.AllowedDomains))
	seen := make(map[string]struct{}, len(cfg.AllowedDomains))
	for _, raw := range cfg.AllowedDomains {
		d, err := NormalizeDomain(raw)
		if err != nil {
			return nil, fmt.Errorf("web: dominio permitido inválido %q: %w", raw, err)
		}
		if _, dup := seen[d]; dup {
			continue
		}
		seen[d] = struct{}{}
		normalized = append(normalized, d)
	}

	ports := map[string]bool{"443": true}
	if len(cfg.AllowedPorts) > 0 {
		ports = make(map[string]bool, len(cfg.AllowedPorts))
		for _, p := range cfg.AllowedPorts {
			trimmed := strings.TrimSpace(p)
			if trimmed != "" {
				ports[trimmed] = true
			}
		}
	}

	maxLen := cfg.MaxURLLength
	if maxLen <= 0 {
		maxLen = MaxURLLength
	}
	maxRedir := cfg.MaxRedirects
	if maxRedir <= 0 {
		maxRedir = MaxRedirects
	}
	dnsTimeout := cfg.DNSTimeout
	if dnsTimeout <= 0 {
		dnsTimeout = DefaultDNSTimeout
	}
	res := cfg.Resolver
	if res == nil {
		res = stdResolver{}
	}

	return &DomainPolicy{
		allowedDomains: normalized,
		allowedPorts:   ports,
		maxURLLength:   maxLen,
		maxRedirects:   maxRedir,
		dnsTimeout:     dnsTimeout,
		resolver:       res,
	}, nil
}

// AllowedDomains returns a defensive copy of the normalized allowlist.
func (p *DomainPolicy) AllowedDomains() []string {
	out := make([]string, len(p.allowedDomains))
	copy(out, p.allowedDomains)
	return out
}

// NormalizeDomain canonicalizes an ASCII hostname and rejects non-ASCII/homograph/punycode spoofing,
// IP literals, localhost, internal TLDs, and malformed labels.
func NormalizeDomain(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "*.")
	trimmed = strings.TrimSuffix(trimmed, ".")
	if trimmed == "" || len(trimmed) > 253 {
		return "", ErrInvalidURL
	}

	// Reject any non-ASCII rune (prevents Cyrillic/Greek/fullwidth IDN homograph spoofing).
	for _, r := range trimmed {
		if r > unicode.MaxASCII || unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", ErrIDNNotAllowed
		}
	}

	lower := strings.ToLower(trimmed)
	if strings.ContainsAny(lower, `/\@%:?#[]`) {
		return "", ErrInvalidURL
	}

	// Reject raw IP literals (v4 or v6) as domains.
	if _, err := netip.ParseAddr(lower); err == nil {
		return "", ErrPrivateIPBlocked
	}

	// Reject local/internal/metadata hostnames explicitly.
	if isBlockedHostname(lower) {
		return "", ErrPrivateIPBlocked
	}

	labels := strings.Split(lower, ".")
	if len(labels) < 2 {
		return "", ErrInvalidURL
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", ErrInvalidURL
		}
		// Reject punycode (xn--) labels to prevent IDN spoofing.
		if strings.HasPrefix(label, "xn--") {
			return "", ErrIDNNotAllowed
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrInvalidURL
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
			if !isAlphaNum && ch != '-' {
				return "", ErrInvalidURL
			}
		}
	}

	return lower, nil
}

// IsDomainAllowed checks exact domain or proper dot-delimited subdomain match.
// Example: "www.gob.mx" matches "gob.mx", while "evilgob.mx" and "gob.mx.evil.com" do NOT.
func (p *DomainPolicy) IsDomainAllowed(host string) bool {
	norm, err := NormalizeDomain(host)
	if err != nil {
		return false
	}
	for _, allowed := range p.allowedDomains {
		if norm == allowed || strings.HasSuffix(norm, "."+allowed) {
			return true
		}
	}
	return false
}

// IntersectDomains filters requested domains against the policy allowlist.
// Returns ErrDomainNotAllowed if the caller attempts to widen the allowlist with any unauthorized domain.
func (p *DomainPolicy) IntersectDomains(requested []string) ([]string, error) {
	if len(requested) == 0 {
		return p.AllowedDomains(), nil
	}
	out := make([]string, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, raw := range requested {
		norm, err := NormalizeDomain(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrDomainNotAllowed, raw)
		}
		if !p.IsDomainAllowed(norm) {
			return nil, fmt.Errorf("%w: %s", ErrDomainNotAllowed, norm)
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

// ValidatedURL holds the canonical URL, normalized host, validated port, and resolved safe IP addresses.
type ValidatedURL struct {
	Raw         string
	Parsed      *url.URL
	Host        string
	Port        string
	ResolvedIPs []netip.Addr
}

// ValidateURLSyntax checks scheme (HTTPS only), length, userinfo, port, IDN/homograph,
// blocked local/metadata names, and allowlist WITHOUT performing DNS lookup.
func (p *DomainPolicy) ValidateURLSyntax(rawURL string) (ValidatedURL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || len(trimmed) > p.maxURLLength {
		return ValidatedURL{}, fmt.Errorf("%w: longitud inválida", ErrInvalidURL)
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return ValidatedURL{}, ErrInvalidURL
		}
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return ValidatedURL{}, ErrInvalidURL
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return ValidatedURL{}, fmt.Errorf("%w: %q", ErrSchemeNotAllowed, u.Scheme)
	}
	if u.Host == "" {
		return ValidatedURL{}, ErrInvalidURL
	}
	if u.User != nil {
		return ValidatedURL{}, fmt.Errorf("%w: no se permiten credenciales en la URL", ErrInvalidURL)
	}

	port := u.Port()
	if port == "" {
		port = "443"
	}
	if !p.allowedPorts[port] {
		return ValidatedURL{}, fmt.Errorf("%w: %s", ErrPortNotAllowed, port)
	}

	rawHost := u.Hostname()
	if ip, err := netip.ParseAddr(rawHost); err == nil {
		if IsBlockedIP(ip) {
			return ValidatedURL{}, fmt.Errorf("%w: %s", ErrPrivateIPBlocked, ip.String())
		}
		// Raw IP literals are never permitted by domain allowlist.
		return ValidatedURL{}, fmt.Errorf("%w: no se permiten direcciones IP literales", ErrDomainNotAllowed)
	}

	normHost, err := NormalizeDomain(rawHost)
	if err != nil {
		return ValidatedURL{}, err
	}
	if !p.IsDomainAllowed(normHost) {
		return ValidatedURL{}, fmt.Errorf("%w: %s", ErrDomainNotAllowed, normHost)
	}

	return ValidatedURL{
		Raw:    u.String(),
		Parsed: u,
		Host:   normHost,
		Port:   port,
	}, nil
}

// ValidateURL performs full syntax + allowlist validation AND resolves DNS verifying that
// EVERY resolved IP address is public and routable (blocking loopback, RFC1918, link-local,
// cloud metadata 169.254.169.254, IPv4-mapped IPv6, multicast, etc.).
func (p *DomainPolicy) ValidateURL(ctx context.Context, rawURL string) (ValidatedURL, error) {
	v, err := p.ValidateURLSyntax(rawURL)
	if err != nil {
		return ValidatedURL{}, err
	}

	ips, err := p.resolveAndValidateHost(ctx, v.Host)
	if err != nil {
		return ValidatedURL{}, err
	}
	v.ResolvedIPs = ips
	return v, nil
}

func (p *DomainPolicy) resolveAndValidateHost(ctx context.Context, host string) ([]netip.Addr, error) {
	dnsCtx, cancel := context.WithTimeout(ctx, p.dnsTimeout)
	defer cancel()

	addrs, err := p.resolver.LookupNetIP(dnsCtx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDNSResolutionFail, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: sin registros A/AAAA para %s", ErrDNSResolutionFail, host)
	}

	safe := make([]netip.Addr, 0, len(addrs))
	for _, rawAddr := range addrs {
		addr := rawAddr.Unmap()
		if IsBlockedIP(addr) {
			return nil, fmt.Errorf("%w: el dominio %s resolvió a una IP bloqueada (%s)", ErrPrivateIPBlocked, host, addr.String())
		}
		safe = append(safe, addr)
	}
	return safe, nil
}

// NewSafeHTTPClient builds an *http.Client protected against SSRF, malicious redirects,
// unauthorized ports/schemes, and DNS rebinding (dials ONLY the already-validated IP literal).
func (p *DomainPolicy) NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	transport := &http.Transport{
		Proxy:                 nil, // Never inherit untrusted proxy env vars that bypass SSRF checks.
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("%w: dirección inválida", ErrInvalidURL)
			}
			if !p.allowedPorts[port] {
				return nil, fmt.Errorf("%w: %s", ErrPortNotAllowed, port)
			}
			normHost, err := NormalizeDomain(host)
			if err != nil {
				return nil, err
			}
			if !p.IsDomainAllowed(normHost) {
				return nil, fmt.Errorf("%w: %s", ErrDomainNotAllowed, normHost)
			}

			// Anti-DNS-rebinding: resolve ONCE, verify EVERY IP, and dial the validated IP directly
			// so Go never performs a second DNS lookup at connect time.
			ips, err := p.resolveAndValidateHost(ctx, normHost)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ip := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= p.maxRedirects {
				return ErrTooManyRedirects
			}
			_, err := p.ValidateURL(req.Context(), req.URL.String())
			return err
		},
	}
}

var (
	prefixCGNAT      = netip.MustParsePrefix("100.64.0.0/10")
	prefixBench      = netip.MustParsePrefix("198.18.0.0/15")
	prefixDoc1       = netip.MustParsePrefix("192.0.2.0/24")
	prefixDoc2       = netip.MustParsePrefix("198.51.100.0/24")
	prefixDoc3       = netip.MustParsePrefix("203.0.113.0/24")
	prefixAWSMetaV6  = netip.MustParsePrefix("fd00:ec2::/32")
	prefixIPv6Doc    = netip.MustParsePrefix("2001:db8::/32")
	prefixIPv4Zero   = netip.MustParsePrefix("0.0.0.0/8")
	prefixIPv4Bcast  = netip.MustParsePrefix("255.255.255.255/32")
)

// IsBlockedIP returns true for loopback, RFC1918 private, CGNAT, link-local,
// cloud metadata (169.254.169.254, fd00:ec2::254), multicast, unspecified, and documentation ranges.
func IsBlockedIP(raw netip.Addr) bool {
	if !raw.IsValid() {
		return true
	}
	ip := raw.Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, blocked := range []netip.Prefix{
		prefixCGNAT,
		prefixBench,
		prefixDoc1,
		prefixDoc2,
		prefixDoc3,
		prefixAWSMetaV6,
		prefixIPv6Doc,
		prefixIPv4Zero,
		prefixIPv4Bcast,
	} {
		if blocked.Contains(ip) {
			return true
		}
	}
	return false
}

func isBlockedHostname(lower string) bool {
	if lower == "localhost" ||
		lower == "metadata.google.internal" ||
		lower == "metadata.goog" ||
		lower == "instance-data" {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa", ".localdomain"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}
