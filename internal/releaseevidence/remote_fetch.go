package releaseevidence

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	remoteFetchTimeout       = 20 * time.Second
	remoteDialTimeout        = 5 * time.Second
	remoteHeaderTimeout      = 5 * time.Second
	maxRemoteReferenceBytes  = 2048
	maxRemoteResolvedAddress = 16
)

var (
	errRemoteResolution = errors.New("remote record DNS resolution failed")
	errRemoteAddress    = errors.New("remote record DNS addresses are not permitted")
	errRemoteDial       = errors.New("remote record connection failed")
)

// FetchRemoteRecord fetches at most 64 KiB from one explicitly allowed HTTPS
// origin. It uses normal system-root TLS verification but no proxy, redirect,
// cookies, credentials, compression, or caller-supplied transport. Success
// establishes the bytes received over HTTPS, not producer identity or retention.
func FetchRemoteRecord(ctx context.Context, reference, allowedOrigin string) ([]byte, error) {
	resolver := &net.Resolver{PreferGo: true}
	dialer := &net.Dialer{Timeout: remoteDialTimeout}
	return fetchRemoteRecord(ctx, reference, allowedOrigin, remoteFetchDependencies{
		lookup: resolver.LookupNetIP,
		dial:   dialer.DialContext,
	})
}

// Dependencies are instance-scoped test seams. There is no production option
// to override DNS policy, use a private address, or disable TLS verification.
type remoteFetchDependencies struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
	roots  *x509.CertPool
}

func fetchRemoteRecord(ctx context.Context, reference, allowedOrigin string, dependencies remoteFetchDependencies) ([]byte, error) {
	parsed, err := validateRemoteRecordReference(reference, allowedOrigin)
	if err != nil {
		return nil, err
	}
	if ctx == nil || dependencies.lookup == nil || dependencies.dial == nil {
		return nil, errors.New("remote record fetch requires a context and transport dependencies")
	}
	ctx, cancel := context.WithTimeout(ctx, remoteFetchTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("remote record fetch interrupted: %w", err)
	}

	host := parsed.Hostname()
	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            remoteRecordDialer(host, dependencies),
		TLSClientConfig:        &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: dependencies.roots},
		TLSHandshakeTimeout:    remoteDialTimeout,
		ResponseHeaderTimeout:  remoteHeaderTimeout,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxConnsPerHost:        1,
		MaxResponseHeaderBytes: 16 << 10,
		// Keep the transport on HTTP/1.1 across supported Go versions. No
		// connection coalescing or alternative protocol can change the peer.
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   remoteFetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, errors.New("remote record request could not be constructed")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("Cache-Control", "no-cache")
	request.Header.Set("User-Agent", "pgworkbench-evidence-fetch/v1")
	response, err := client.Do(request)
	if err != nil {
		return nil, safeRemoteFetchError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote record response status must be 200 (received %d)", response.StatusCode)
	}
	encodings := response.Header.Values("Content-Encoding")
	if len(encodings) > 1 || len(encodings) == 1 && !strings.EqualFold(strings.TrimSpace(encodings[0]), "identity") {
		return nil, errors.New("remote record response content encoding is not permitted")
	}
	return readRemoteRecordBody(ctx, response.Body, response.ContentLength)
}

func readRemoteRecordBody(ctx context.Context, body io.Reader, contentLength int64) ([]byte, error) {
	if contentLength > maxGateRecordBytes {
		return nil, errors.New("remote record response exceeds the 64 KiB limit")
	}
	content, err := io.ReadAll(io.LimitReader(body, maxGateRecordBytes+1))
	// A canceled request can still end in a clean EOF, which ReadAll treats as success.
	if err != nil || ctx.Err() != nil {
		return nil, safeRemoteFetchError(ctx, err)
	}
	if len(content) > maxGateRecordBytes {
		return nil, errors.New("remote record response exceeds the 64 KiB limit")
	}
	if contentLength >= 0 && int64(len(content)) != contentLength {
		return nil, errors.New("remote record response length does not match its content length")
	}
	if len(content) == 0 {
		return nil, errors.New("remote record response is empty")
	}
	return content, nil
}

func validateRemoteRecordReference(reference, allowedOrigin string) (*url.URL, error) {
	if len(reference) == 0 || len(reference) > maxRemoteReferenceBytes || len(allowedOrigin) == 0 || len(allowedOrigin) > 261 {
		return nil, errors.New("remote record reference and allowed origin must have bounded nonempty lengths")
	}
	origin, err := url.Parse(allowedOrigin)
	if err != nil || origin.Scheme != "https" || origin.Opaque != "" || origin.User != nil || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || origin.RawFragment != "" || origin.Path != "" || origin.RawPath != "" || !canonicalRemoteHostname(origin.Host) || allowedOrigin != "https://"+origin.Host {
		return nil, errors.New("allowed origin must be canonical https:// followed by a lowercase DNS hostname, without a port or path")
	}
	parsed, err := url.Parse(reference)
	if err != nil || parsed.Scheme != "https" || parsed.Opaque != "" || parsed.User != nil || parsed.Host != origin.Host || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" || strings.ContainsAny(reference, "%?#") || parsed.RawPath != "" || !canonicalRemotePath(parsed.Path) || reference != "https://"+origin.Host+parsed.Path {
		return nil, errors.New("remote record reference must use the exact allowed origin and a canonical unescaped object path, without credentials, query, or fragment")
	}
	return parsed, nil
}

func canonicalRemoteHostname(host string) bool {
	if len(host) > 253 || strings.ToLower(host) != host {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if !(character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || character == '-') {
				return false
			}
		}
	}
	// An alphabetic final label excludes legacy numeric IPv4 spellings and
	// preserves an unambiguous DNS authority, rather than an IP literal.
	for _, character := range labels[len(labels)-1] {
		if character < 'a' || character > 'z' {
			return false
		}
	}
	return true
}

func canonicalRemotePath(path string) bool {
	if len(path) < 2 || path[0] != '/' {
		return false
	}
	for _, segment := range strings.Split(path[1:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		for _, character := range segment {
			if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || strings.ContainsRune("-._~", character)) {
				return false
			}
		}
	}
	return true
}

func remoteRecordDialer(host string, dependencies remoteFetchDependencies) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != net.JoinHostPort(host, "443") {
			return nil, errRemoteAddress
		}
		ctx, cancel := context.WithTimeout(ctx, remoteDialTimeout)
		defer cancel()
		// The trailing dot prevents resolver search suffixes from changing the
		// requested hostname. Resolve once, validate the whole answer before
		// any connection, then dial only literal validated addresses.
		addresses, err := dependencies.lookup(ctx, "ip", host+".")
		if err != nil {
			return nil, errRemoteResolution
		}
		if len(addresses) == 0 || len(addresses) > maxRemoteResolvedAddress {
			return nil, errRemoteAddress
		}
		for _, resolved := range addresses {
			if !permittedRemoteAddress(resolved) {
				return nil, errRemoteAddress
			}
		}
		for _, resolved := range addresses {
			connection, err := dependencies.dial(ctx, "tcp", net.JoinHostPort(resolved.String(), "443"))
			if err == nil {
				return connection, nil
			}
			if ctx.Err() != nil {
				break
			}
		}
		return nil, errRemoteDial
	}
}

// This conservative policy excludes entire special-purpose allocations, even
// where IANA lists a globally reachable exception. IPv6 is restricted to the
// ordinary global-unicast allocation, excluding transition and special space.
// Registry references: https://www.iana.org/assignments/iana-ipv4-special-registry
// and https://www.iana.org/assignments/iana-ipv6-special-registry.
var remoteExcludedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
}

var remoteIPv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

func permittedRemoteAddress(address netip.Addr) bool {
	if !address.IsValid() || address.Zone() != "" || address.Is4In6() || !address.IsGlobalUnicast() || address.IsPrivate() {
		return false
	}
	if address.Is6() && !remoteIPv6GlobalUnicast.Contains(address) {
		return false
	}
	for _, prefix := range remoteExcludedNetworks {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func safeRemoteFetchError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("remote record fetch interrupted: %w", ctx.Err())
	}
	for _, classified := range []error{errRemoteResolution, errRemoteAddress, errRemoteDial} {
		if errors.Is(err, classified) {
			return classified
		}
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return errors.New("remote record HTTPS request timed out")
	}
	// net/http errors can contain URLs, resolver addresses, certificate data,
	// or response text. None of that crosses this diagnostic boundary.
	return errors.New("remote record HTTPS request or response failed")
}
