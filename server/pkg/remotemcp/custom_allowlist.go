package remotemcp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

// CustomMCPAllowedHostsEnv lists comma-separated hosts (exact host, host:port,
// IP, or *.suffix) that self-hosted deployments explicitly authorize for custom
// HTTP/intranet MCP servers. When empty, only public HTTPS endpoints are allowed.
const CustomMCPAllowedHostsEnv = "MULTICA_CUSTOM_MCP_ALLOWED_HOSTS"

var alwaysBlockedMetadataPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.169.254/32"), // AWS / GCP / Azure IMDS
	netip.MustParsePrefix("169.254.170.2/32"),   // AWS ECS task metadata
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud metadata
	netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS IPv6 IMDS
}

// CustomMCPAllowedHosts parses MULTICA_CUSTOM_MCP_ALLOWED_HOSTS.
func CustomMCPAllowedHosts() []string {
	raw := strings.TrimSpace(os.Getenv(CustomMCPAllowedHostsEnv))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.ToLower(strings.TrimSpace(p)); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// IsAlwaysBlockedMetadataIP reports whether an IP belongs to cloud metadata
// services that must never be dialed regardless of host allowlist settings.
func IsAlwaysBlockedMetadataIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	for _, prefix := range alwaysBlockedMetadataPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func customHostMatchesAllowlist(endpoint *url.URL, allowlist []string) bool {
	if endpoint == nil || len(allowlist) == 0 {
		return false
	}
	hostOnly := strings.ToLower(strings.TrimSuffix(endpoint.Hostname(), "."))
	hostPort := strings.ToLower(endpoint.Host)
	for _, entry := range allowlist {
		entry = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(entry), "."))
		if entry == "" {
			continue
		}
		if hostOnly == entry || hostPort == entry {
			return true
		}
		if strings.HasPrefix(entry, "*.") {
			suffix := strings.TrimPrefix(entry, "*")
			if strings.HasSuffix(hostOnly, suffix) && hostOnly != strings.TrimPrefix(suffix, ".") {
				return true
			}
		}
	}
	return false
}

func isControlPlaneLoopback(endpoint *url.URL, addr netip.Addr) bool {
	if !addr.Unmap().IsLoopback() || endpoint == nil {
		return false
	}
	// Dedicated stateless MCP proxy routes (/mcp/...) behind the same reverse proxy
	// are explicitly separated from control-plane /api/* routes.
	if strings.HasPrefix(endpoint.Path, "/mcp/") {
		return false
	}
	port := endpoint.Port()
	if port == "" {
		if endpoint.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	controlPorts := map[string]struct{}{"8080": {}}
	if p := strings.TrimSpace(os.Getenv("PORT")); p != "" {
		controlPorts[p] = struct{}{}
	}
	if apiURL := strings.TrimSpace(os.Getenv("MULTICA_API_URL")); apiURL != "" {
		if u, err := url.Parse(apiURL); err == nil && u.Port() != "" {
			controlPorts[u.Port()] = struct{}{}
		}
	}
	_, blocked := controlPorts[port]
	return blocked
}

// ValidateCustomMCPEndpoint enforces P3-D1 SSRF protection for workspace custom
// HTTP MCP servers. By default only public HTTPS endpoints are permitted; when
// MULTICA_CUSTOM_MCP_ALLOWED_HOSTS matches the host, http:// and private IPs
// are permitted while cloud metadata and control-plane loopback stay blocked.
func ValidateCustomMCPEndpoint(ctx context.Context, raw string, resolver Resolver) (*url.URL, bool, error) {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, false, fmt.Errorf("parse endpoint: %w", err)
	}
	if endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return nil, false, errors.New("endpoint must be a valid HTTP(S) URL without userinfo or fragment")
	}
	if endpoint.Scheme != "https" && endpoint.Scheme != "http" {
		return nil, false, errors.New("endpoint scheme must be https or http")
	}

	allowlist := CustomMCPAllowedHosts()
	allowPrivate := isDevOrigin(endpoint) || customHostMatchesAllowlist(endpoint, allowlist)
	if !allowPrivate {
		u, err := ValidatePublicHTTPSEndpoint(ctx, raw, nil, resolver)
		return u, false, err
	}

	if resolver == nil {
		resolver = net.DefaultResolver
	}
	host := strings.ToLower(strings.TrimSuffix(endpoint.Hostname(), "."))
	var addresses []netip.Addr
	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		addresses = []netip.Addr{ip}
	} else {
		addresses, err = resolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(addresses) == 0 {
			return nil, false, fmt.Errorf("resolve endpoint host: %w", err)
		}
	}
	for _, address := range addresses {
		unmapped := address.Unmap()
		if IsAlwaysBlockedMetadataIP(unmapped) {
			return nil, false, fmt.Errorf("endpoint host resolves to blocked metadata address %s", unmapped)
		}
		if isControlPlaneLoopback(endpoint, unmapped) {
			return nil, false, errors.New("endpoint targets the Multica control-plane loopback port")
		}
	}
	return endpoint, true, nil
}

// NewCustomMCPHTTPClient builds a DNS-rebinding-safe HTTP client for workspace
// custom HTTP MCP servers with redirects and proxies disabled.
func NewCustomMCPHTTPClient(endpoint *url.URL, allowPrivate bool) *http.Client {
	devOrigin := isDevOrigin(endpoint)
	dialer := &net.Dialer{Timeout: ConnectTimeout, KeepAlive: 30 * time.Second}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if devOrigin {
		if config := devTLSConfig(); config != nil {
			transport.TLSClientConfig = config
		}
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(endpoint.Hostname(), ".")) {
			return nil, errors.New("custom MCP redirect changed endpoint host")
		}
		var addresses []netip.Addr
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			addresses = []netip.Addr{ip}
		} else {
			addresses, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(addresses) == 0 {
				return nil, fmt.Errorf("resolve endpoint host: %w", err)
			}
		}
		for _, candidate := range addresses {
			candidate = candidate.Unmap()
			if IsAlwaysBlockedMetadataIP(candidate) {
				return nil, errors.New("custom MCP endpoint resolved to a blocked metadata address")
			}
			if isControlPlaneLoopback(endpoint, candidate) {
				return nil, errors.New("custom MCP endpoint resolved to the Multica control-plane loopback port")
			}
			if !allowPrivate && !devOrigin && !isPublicAddress(candidate) {
				return nil, errors.New("custom MCP endpoint resolved to a non-public address")
			}
			connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.String(), port))
			if dialErr == nil {
				return connection, nil
			}
		}
		return nil, errors.New("connect to custom MCP endpoint failed")
	}
	return &http.Client{
		Timeout:   CallTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("custom MCP redirects are not allowed")
		},
	}
}

// DiscoverCustomMCP discovers tools on a workspace custom HTTP MCP server using
// the P3-D1 SSRF allowlist policy.
func DiscoverCustomMCP(ctx context.Context, rawEndpoint string, headers http.Header) ([]Tool, string, error) {
	endpoint, allowPrivate, err := ValidateCustomMCPEndpoint(ctx, rawEndpoint, nil)
	if err != nil {
		return nil, "", err
	}
	client := NewCustomMCPHTTPClient(endpoint, allowPrivate)
	return discoverWithClient(ctx, client, endpoint, nil, headers, nil)
}
