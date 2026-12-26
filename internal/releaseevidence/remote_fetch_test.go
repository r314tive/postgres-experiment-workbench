package releaseevidence

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

const remoteTestOrigin = "https://evidence.example.org"
const remoteTestReference = remoteTestOrigin + "/releases/v1.2.3/record.json"

func TestRemoteRecordReferencePolicy(t *testing.T) {
	valid := []string{
		remoteTestReference,
		remoteTestOrigin + "/a-_.~b/A1.json",
		"https://xn--evidence-example.org/record.json",
	}
	for _, reference := range valid {
		origin := remoteTestOrigin
		if strings.Contains(reference, "xn--") {
			origin = "https://xn--evidence-example.org"
		}
		if _, err := validateRemoteRecordReference(reference, origin); err != nil {
			t.Errorf("valid reference rejected: %s: %v", reference, err)
		}
	}
	invalid := []struct{ reference, origin string }{
		{"", remoteTestOrigin},
		{remoteTestReference, ""},
		{remoteTestReference, remoteTestOrigin + "/"},
		{remoteTestReference, remoteTestOrigin + "/path"},
		{remoteTestReference, remoteTestOrigin + "?secret"},
		{remoteTestReference, remoteTestOrigin + "#secret"},
		{remoteTestReference, "https://secret@evidence.example.org"},
		{remoteTestReference, "https://evidence.example.org:443"},
		{remoteTestReference, "https://evidence.example.org:0443"},
		{remoteTestReference, "https://EVIDENCE.example.org"},
		{remoteTestReference, "https://evidence.example.org."},
		{remoteTestReference, "https://evidence..example.org"},
		{remoteTestReference, "https://evidence.-example.org"},
		{remoteTestReference, "https://evidence.example-.org"},
		{remoteTestReference, "https://evidence_example.org"},
		{remoteTestReference, "https://" + strings.Repeat("a", 64) + ".org"},
		{remoteTestReference, "https://localhost"},
		{remoteTestReference, "https://127.0.0.1"},
		{remoteTestReference, "https://127.1"},
		{remoteTestReference, "https://2130706433"},
		{remoteTestReference, "https://0x7f.0x0.0x0.0x1"},
		{remoteTestReference, "https://[::1]"},
		{remoteTestReference, "https://évidence.example.org"},
		{"http://evidence.example.org/record.json", remoteTestOrigin},
		{"HTTPS://evidence.example.org/record.json", remoteTestOrigin},
		{"https://EVIDENCE.example.org/record.json", remoteTestOrigin},
		{"https://elsewhere.example.org/record.json", remoteTestOrigin},
		{"https://evidence.example.org.evil.org/record.json", remoteTestOrigin},
		{"https://secret@evidence.example.org/record.json", remoteTestOrigin},
		{"https://evidence.example.org:443/record.json", remoteTestOrigin},
		{remoteTestOrigin, remoteTestOrigin},
		{remoteTestOrigin + "/", remoteTestOrigin},
		{remoteTestReference + "?secret", remoteTestOrigin},
		{remoteTestReference + "?", remoteTestOrigin},
		{remoteTestReference + "#", remoteTestOrigin},
		{remoteTestReference + "#secret", remoteTestOrigin},
		{remoteTestReference + "/", remoteTestOrigin},
		{remoteTestOrigin + "//record.json", remoteTestOrigin},
		{remoteTestOrigin + "/./record.json", remoteTestOrigin},
		{remoteTestOrigin + "/a/../record.json", remoteTestOrigin},
		{remoteTestOrigin + "/%2e%2e/record.json", remoteTestOrigin},
		{remoteTestOrigin + "/%72ecord.json", remoteTestOrigin},
		{remoteTestOrigin + "/space here.json", remoteTestOrigin},
		{remoteTestOrigin + "/record;secret.json", remoteTestOrigin},
		{remoteTestOrigin + "/record\\secret.json", remoteTestOrigin},
		{remoteTestOrigin + "/record\nsecret.json", remoteTestOrigin},
		{remoteTestOrigin + "/" + strings.Repeat("a", maxRemoteReferenceBytes), remoteTestOrigin},
	}
	for index, value := range invalid {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			_, err := FetchRemoteRecord(context.Background(), value.reference, value.origin)
			if err == nil {
				t.Fatal("invalid reference unexpectedly accepted")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("error leaked the supplied secret: %v", err)
			}
		})
	}
}

func TestRemoteAddressPolicy(t *testing.T) {
	for _, value := range []string{"8.8.8.8", "1.1.1.1", "192.0.3.1", "198.20.0.1", "2001:4860:4860::8888", "2606:4700:4700::1111"} {
		if !permittedRemoteAddress(netip.MustParseAddr(value)) {
			t.Errorf("ordinary public address rejected: %s", value)
		}
	}
	blocked := []string{
		"0.0.0.0", "0.1.2.3", "10.0.0.1", "100.64.0.1", "100.127.255.254",
		"127.0.0.1", "127.255.255.254", "169.254.169.254", "172.16.0.1", "172.31.255.254",
		"192.0.0.9", "192.0.2.1", "192.31.196.1", "192.52.193.1", "192.88.99.1", "192.168.0.1", "192.175.48.1",
		"198.18.0.1", "198.19.255.254", "198.51.100.1", "203.0.113.1", "224.0.0.1", "239.255.255.254", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::192.168.0.1", "::ffff:127.0.0.1", "::ffff:8.8.8.8",
		"64:ff9b::a00:1", "64:ff9b:1::1", "100::1", "100:0:0:1::1",
		"2001::1", "2001:1::1", "2001:2::1", "2001:20::1", "2001:db8::1", "2002:7f00:1::1", "2620:4f:8000::1",
		"3fff::1", "3fff:fff::1", "4000::1", "5f00::1", "fc00::1", "fd00::1", "fe80::1", "fec0::1", "ff02::1", "2001:4860::1%eth0",
	}
	for _, value := range blocked {
		if permittedRemoteAddress(netip.MustParseAddr(value)) {
			t.Errorf("special address was permitted: %s", value)
		}
	}
	if permittedRemoteAddress(netip.Addr{}) {
		t.Fatal("invalid address was permitted")
	}
}

func TestRemoteRecordDNSAnswerValidatedBeforeDial(t *testing.T) {
	tests := []struct {
		name      string
		addresses []netip.Addr
		lookupErr error
		want      error
	}{
		{"no addresses", nil, nil, errRemoteAddress},
		{"too many addresses", make([]netip.Addr, maxRemoteResolvedAddress+1), nil, errRemoteAddress},
		{"invalid address", []netip.Addr{{}}, nil, errRemoteAddress},
		{"private after public", []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")}, nil, errRemoteAddress},
		{"private before public", []netip.Addr{netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("8.8.8.8")}, nil, errRemoteAddress},
		{"mapped address", []netip.Addr{netip.MustParseAddr("::ffff:8.8.8.8")}, nil, errRemoteAddress},
		{"resolver failure", nil, errors.New("secret resolver information"), errRemoteResolution},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var lookups, dials atomic.Int32
			dependencies := remoteFetchDependencies{
				lookup: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
					lookups.Add(1)
					if network != "ip" || host != "evidence.example.org." {
						t.Errorf("unexpected lookup %q %q", network, host)
					}
					return test.addresses, test.lookupErr
				},
				dial: func(context.Context, string, string) (net.Conn, error) {
					dials.Add(1)
					return nil, errors.New("unexpected connection")
				},
			}
			_, err := fetchRemoteRecord(context.Background(), remoteTestReference, remoteTestOrigin, dependencies)
			if !errors.Is(err, test.want) || lookups.Load() != 1 || dials.Load() != 0 {
				t.Fatalf("err=%v lookups=%d dials=%d", err, lookups.Load(), dials.Load())
			}
		})
	}
}

func TestRemoteRecordHTTPSExactBytesAndRequest(t *testing.T) {
	content := []byte("{\n  \"record\": \"exact bytes\"\n}\n")
	var calls atomic.Int32
	server, dependencies := remoteTLSFixture(t, "evidence.example.org", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.Method != "GET" || request.Host != "evidence.example.org" || request.URL.RequestURI() != "/releases/v1.2.3/record.json" || request.TLS.ServerName != "evidence.example.org" {
			t.Errorf("unexpected HTTPS request identity: %s %s %s SNI=%s", request.Method, request.Host, request.URL, request.TLS.ServerName)
		}
		if request.Header.Get("Accept-Encoding") != "identity" || request.Header.Get("Authorization") != "" || request.Header.Get("Proxy-Authorization") != "" || request.Header.Get("Cookie") != "" || request.Header.Get("Referer") != "" {
			t.Errorf("unexpected request credentials or encoding: %#v", request.Header)
		}
		writer.Header().Set("Set-Cookie", "secret=session")
		_, _ = writer.Write(content)
	}))
	_ = server
	var proxies atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxies.Add(1) }))
	t.Cleanup(proxy.Close)
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	for range 2 {
		got, err := fetchRemoteRecord(context.Background(), remoteTestReference, remoteTestOrigin, dependencies)
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("got=%q err=%v", got, err)
		}
	}
	if calls.Load() != 2 || proxies.Load() != 0 {
		t.Fatalf("requests=%d proxy requests=%d", calls.Load(), proxies.Load())
	}
}

func TestRemoteRecordRejectsRedirectWithoutFollowing(t *testing.T) {
	for _, location := range []string{
		remoteTestOrigin + "/other.json",
		"https://secret:password@elsewhere.example.org/record.json?token=secret",
		"http://127.0.0.1/admin",
	} {
		t.Run(location, func(t *testing.T) {
			var requests atomic.Int32
			_, dependencies := remoteTLSFixture(t, "evidence.example.org", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				writer.Header().Set("Location", location)
				writer.WriteHeader(http.StatusFound)
				_, _ = io.WriteString(writer, "secret redirect body")
			}))
			_, err := fetchRemoteRecord(context.Background(), remoteTestReference, remoteTestOrigin, dependencies)
			if err == nil || !strings.Contains(err.Error(), "received 302") || strings.Contains(err.Error(), "secret") || requests.Load() != 1 {
				t.Fatalf("err=%v requests=%d", err, requests.Load())
			}
		})
	}
}

func TestRemoteRecordResponseBoundsAndFailure(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{"maximum bytes", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte{'a'}, maxGateRecordBytes))
		}, ""},
		{"oversize content length", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(maxGateRecordBytes+1))
			w.WriteHeader(200)
		}, "exceeds the 64 KiB limit"},
		{"oversize chunked", func(w http.ResponseWriter, r *http.Request) {
			w.(http.Flusher).Flush()
			_, _ = w.Write(bytes.Repeat([]byte{'a'}, maxGateRecordBytes+1))
		}, "exceeds the 64 KiB limit"},
		{"empty", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }, "response is empty"},
		{"unauthorized", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("WWW-Authenticate", "Basic realm=secret")
			w.WriteHeader(401)
			_, _ = io.WriteString(w, "secret error body")
		}, "received 401"},
		{"partial content", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(206) }, "received 206"},
		{"not modified", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(304) }, "received 304"},
		{"gzip", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = io.WriteString(w, "secret compressed body")
		}, "content encoding is not permitted"},
		{"multiple encoding", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Content-Encoding", "identity")
			w.Header().Add("Content-Encoding", "gzip")
			_, _ = io.WriteString(w, "secret compressed body")
		}, "content encoding is not permitted"},
		{"early EOF", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "short")
		}, "request or response failed"},
		{"oversize headers", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Large", strings.Repeat("s", 20<<10))
			_, _ = io.WriteString(w, "body")
		}, "request or response failed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, dependencies := remoteTLSFixture(t, "evidence.example.org", test.handler)
			got, err := fetchRemoteRecord(context.Background(), remoteTestReference, remoteTestOrigin, dependencies)
			if test.wantErr == "" {
				if err != nil || len(got) != maxGateRecordBytes {
					t.Fatalf("bytes=%d err=%v", len(got), err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) || strings.Contains(err.Error(), "secret") || got != nil {
				t.Fatalf("bytes=%d err=%v, want %q without partial body", len(got), err, test.wantErr)
			}
		})
	}
}

func TestRemoteRecordTLSAuthenticatesRootsAndHostname(t *testing.T) {
	for _, test := range []struct{ name, hostname string }{
		{"untrusted root", "evidence.example.org"},
		{"wrong hostname", "elsewhere.example.org"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			_, dependencies := remoteTLSFixture(t, test.hostname, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_, _ = io.WriteString(w, "secret content")
			}))
			if test.name == "untrusted root" {
				dependencies.roots = x509.NewCertPool()
			}
			_, err := fetchRemoteRecord(context.Background(), remoteTestReference, remoteTestOrigin, dependencies)
			if err == nil || strings.Contains(err.Error(), "secret") || requests.Load() != 0 {
				t.Fatalf("err=%v requests=%d", err, requests.Load())
			}
		})
	}
}

type cancelAtEOF struct {
	cancel context.CancelFunc
}

func (r cancelAtEOF) Read(p []byte) (int, error) {
	r.cancel()
	return copy(p, "{"), io.EOF
}

func TestRemoteRecordCanceledAtEOF(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	got, err := readRemoteRecordBody(ctx, cancelAtEOF{cancel}, -1)
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("bytes=%d err=%v, want no bytes and context.Canceled", len(got), err)
	}
}

func TestRemoteRecordCancellationAndDeadlines(t *testing.T) {
	for _, stage := range []string{"lookup", "dial", "headers", "body"} {
		t.Run(stage, func(t *testing.T) {
			_, dependencies := remoteTLSFixture(t, "evidence.example.org", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if stage == "body" {
					_, _ = io.WriteString(w, "{")
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			if stage == "lookup" {
				dependencies.lookup = func(ctx context.Context, network, hostname string) ([]netip.Addr, error) {
					if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > remoteDialTimeout {
						t.Error("DNS lookup lacks the bounded connection deadline")
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			if stage == "dial" {
				dependencies.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
					if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > remoteDialTimeout {
						t.Error("dial lacks the bounded connection deadline")
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			started := time.Now()
			got, err := fetchRemoteRecord(ctx, remoteTestReference, remoteTestOrigin, dependencies)
			if !errors.Is(err, context.DeadlineExceeded) || got != nil || time.Since(started) > 2*time.Second {
				t.Fatalf("bytes=%d err=%v elapsed=%s", len(got), err, time.Since(started))
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := FetchRemoteRecord(ctx, remoteTestReference, remoteTestOrigin); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request returned %v", err)
	}
	if _, err := FetchRemoteRecord(nil, remoteTestReference, remoteTestOrigin); err == nil {
		t.Fatal("nil context unexpectedly accepted")
	}
}

func TestRemoteRecordDialUsesOneValidatedSnapshot(t *testing.T) {
	var lookups int
	var dials []string
	dependencies := remoteFetchDependencies{
		lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			lookups++
			if lookups > 1 {
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("2001:4860:4860::8888")}, nil
		},
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials = append(dials, network+" "+address)
			return nil, errors.New("secret dial error")
		},
	}
	dial := remoteRecordDialer("evidence.example.org", dependencies)
	if _, err := dial(context.Background(), "tcp", "evidence.example.org:443"); !errors.Is(err, errRemoteDial) {
		t.Fatalf("dial returned %v", err)
	}
	if lookups != 1 || strings.Join(dials, ",") != "tcp 8.8.8.8:443,tcp [2001:4860:4860::8888]:443" {
		t.Fatalf("lookups=%d dials=%v", lookups, dials)
	}
	for _, target := range []string{"elsewhere.example.org:443", "evidence.example.org:80", "127.0.0.1:443"} {
		if _, err := dial(context.Background(), "tcp", target); !errors.Is(err, errRemoteAddress) {
			t.Fatalf("unapproved target returned %v", err)
		}
	}
	if _, err := dial(context.Background(), "udp", "evidence.example.org:443"); !errors.Is(err, errRemoteAddress) {
		t.Fatalf("unapproved network returned %v", err)
	}
	if lookups != 1 {
		t.Fatalf("unapproved target reached DNS: %d lookups", lookups)
	}
}

func TestRemoteObjectCaptureOverVerifiedHTTPS(t *testing.T) {
	for _, tamper := range []bool{false, true} {
		t.Run(fmt.Sprintf("tamper=%t", tamper), func(t *testing.T) {
			options, originalIndex, record := remoteObjectFixture(t)
			served := append([]byte(nil), record...)
			if tamper {
				// Whitespace preserves the JSON meaning but changes the exact
				// remotely served object bound by the attached gate digest.
				served = append(served, '\n')
			}
			var requests atomic.Int32
			server, dependencies := remoteTLSFixture(t, "evidence.example.test", http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				if request.URL.RequestURI() != "/releases/drivers.json" || request.Host != "evidence.example.test" || request.TLS.ServerName != "evidence.example.test" {
					t.Errorf("unexpected integration request identity: host=%s uri=%s SNI=%s", request.Host, request.URL.RequestURI(), request.TLS.ServerName)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write(served)
			}))
			dependencies.lookup = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				if network != "ip" || host != "evidence.example.test." {
					return nil, errors.New("unexpected integration DNS request")
				}
				return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
			}
			fetch := func(ctx context.Context, reference, origin string) ([]byte, error) {
				return fetchRemoteRecord(ctx, reference, origin, dependencies)
			}
			now := func() time.Time { return time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC) }
			result, captureErr := captureRemoteObject(context.Background(), options, fetch, now, publishRemoteObjectAt)
			server.Close()
			if _, err := server.Listener.Accept(); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("owned TLS listener did not shut down: %v", err)
			}
			if requests.Load() != 1 {
				t.Fatalf("capture made %d actual HTTPS requests, want one", requests.Load())
			}
			if !bytes.Equal(originalIndex, mustRead(t, options.IndexPath)) {
				t.Fatal("HTTPS observation changed the original attached index")
			}
			if tamper {
				if captureErr == nil || !strings.Contains(captureErr.Error(), "digest or size does not match") || !reflect.DeepEqual(result, RemoteObjectCaptureResult{}) {
					t.Fatalf("tampered served bytes yielded result=%+v err=%v", result, captureErr)
				}
				if _, err := os.Lstat(options.Output); !os.IsNotExist(err) {
					t.Fatalf("tampered HTTPS content produced an output: %v", err)
				}
				return
			}
			if captureErr != nil || !result.RemoteBytesChecked || !result.Verification.Valid || result.Verification.IndexVerification.Decision != DecisionNoGo || result.Verification.Assurance != remoteObjectAssurance() {
				t.Fatalf("capture result=%+v err=%v", result, captureErr)
			}
			// The listener is already closed: verification must rely entirely
			// on the retained bytes and cannot accidentally refetch the URI.
			verified, err := VerifyRemoteObjectFile(options.Output)
			if err != nil || !reflect.DeepEqual(verified, result.Verification) || verified.RemoteRechecked || verified.Assurance.AuthorizationEligible || verified.IndexVerification.AuthorizationEligible {
				t.Fatalf("offline verification=%+v err=%v", verified, err)
			}
			content := mustRead(t, options.Output)
			if digestExactBytes(content) != result.Digest {
				t.Fatal("captured output digest does not bind persisted bytes")
			}
			registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
			if err != nil {
				t.Fatal(err)
			}
			if err := registry.ValidateJSON("release-remote-object.schema.json", content); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func remoteTLSFixture(t *testing.T, hostname string, handler http.Handler) (*httptest.Server, remoteFetchDependencies) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: hostname},
		DNSNames:              []string{hostname},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, publicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: privateKey}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	dependencies := remoteFetchDependencies{
		lookup: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			if network != "ip" || host != "evidence.example.org." {
				return nil, errors.New("unexpected fixture DNS request")
			}
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		},
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != "8.8.8.8:443" {
				return nil, errors.New("unexpected fixture dial request")
			}
			// Only this test-local seam maps a validated public fixture IP to
			// the owned loopback server. The production dialer has no mapping.
			return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
		},
		roots: roots,
	}
	return server, dependencies
}
