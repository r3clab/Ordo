package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r3clab/Ordo/internal/spec"
	"github.com/r3clab/Ordo/internal/splice"
)

// through returns a client whose requests go to the proxy for hosts, all of which resolve to origin.
func through(t *testing.T, origin string, hosts ...string) *http.Client {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "proxy")
	l, err := splice.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		_ = serve(l, spec.Network{Allow: hosts}, func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, origin)
		})
	}()
	return &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "proxy"}),
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "socket"))
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
}

func TestProxyReachesOnlyAllowedHosts(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprintf(w, "%s %s", r.Host, r.URL.Path) })
	for scheme, origin := range map[string]*httptest.Server{"http": httptest.NewServer(handler), "https": httptest.NewTLSServer(handler)} {
		defer origin.Close()
		client := through(t, origin.Listener.Addr().String(), "example.com")
		for host, want := range map[string]int{"example.com": 200, "api.example.com": 200, "notexample.com": 403, "example.com.evil.org": 403} {
			resp, err := client.Get(scheme + "://" + host + "/path")
			if scheme == "https" && want == 403 {
				if err == nil || !strings.Contains(err.Error(), "Forbidden") {
					t.Fatalf("%s tunnel to %s: %v", scheme, host, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s://%s: %v", scheme, host, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != want || want == 200 && string(body) != host+" /path" {
				t.Fatalf("%s://%s answered %d %q", scheme, host, resp.StatusCode, body)
			}
		}
	}
}

func TestProxyRefusesRequestsThatNameNoHost(t *testing.T) {
	client := through(t, "127.0.0.1:1", "example.com")
	conn, err := client.Transport.(*http.Transport).DialContext(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET /path HTTP/1.1\r\nHost: example.com\r\n\r\n")
	answer := make([]byte, 12)
	if _, err := io.ReadFull(conn, answer); err != nil || string(answer) != "HTTP/1.1 400" {
		t.Fatalf("answer %q: %v", answer, err)
	}
}

func TestProxyConnectsOnlyToPublicAddresses(t *testing.T) {
	for address, want := range map[string]bool{
		"93.184.216.34:443":        true,
		"[2606:2800:220:1::1]:443": true,
		"100.63.255.255:80":        true,
		"127.0.0.1:22":             false,
		"[::1]:22":                 false,
		"[::ffff:127.0.0.1]:22":    false,
		"0.0.0.0:80":               false,
		"169.254.169.254:80":       false,
		"[fe80::1%eth0]:80":        false,
		"10.0.0.5:80":              false,
		"172.16.0.1:80":            false,
		"192.168.1.1:80":           false,
		"[::ffff:10.0.0.5]:80":     false,
		"100.64.0.1:80":            false,
		"[fd00::1]:80":             false,
		"224.0.0.1:80":             false,
		"not-an-address":           false,
	} {
		if err := public("tcp", address, nil); (err == nil) != want {
			t.Fatalf("connects to %s: %v", address, !want)
		}
	}
}
