// Package proxy is the HTTP proxy through which a task with an allowlist reaches the hosts on it.
package proxy

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"syscall"
	"time"

	"github.com/r3clab/Ordo/internal/spec"
	"github.com/r3clab/Ordo/internal/splice"
)

// Serve answers proxy requests on l, CONNECT tunnels and plain HTTP alike, for the hosts n allows.
func Serve(l net.Listener, n spec.Network) error { return serve(l, n, dialer.DialContext) }

type dial func(ctx context.Context, network, address string) (net.Conn, error)

func serve(l net.Listener, n spec.Network, dial dial) error {
	// A transport of its own takes no proxy from the environment.
	transport := &http.Transport{DialContext: dial, IdleConnTimeout: time.Minute}
	forward := &httputil.ReverseProxy{Rewrite: func(*httputil.ProxyRequest) {}, Transport: transport}
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch host := r.URL.Hostname(); {
		case host == "":
			http.Error(w, "ordo: this is an HTTP proxy, which takes CONNECT and absolute URLs", http.StatusBadRequest)
		case !n.Allows(host):
			http.Error(w, "ordo: this job's network does not allow "+host, http.StatusForbidden)
		case r.Method == http.MethodConnect:
			tunnel(w, r, dial)
		default:
			forward.ServeHTTP(w, r)
		}
	})}
	return server.Serve(l)
}

// An allowed name is no way to the machine the proxy runs on or to its network: whatever the name
// resolves to, the proxy connects only to a public address.
var dialer = &net.Dialer{Timeout: 30 * time.Second, Control: public}

// IsPrivate leaves out the range carriers and overlay networks share.
var shared = netip.MustParsePrefix("100.64.0.0/10")

func public(_, address string, _ syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := target.Addr().Unmap(); !ip.IsGlobalUnicast() || ip.IsPrivate() || shared.Contains(ip) {
		return fmt.Errorf("%s is not a public address", ip)
	}
	return nil
}

func tunnel(w http.ResponseWriter, r *http.Request, dial dial) {
	upstream, err := dial(r.Context(), "tcp", r.URL.Host)
	if err != nil {
		http.Error(w, "ordo: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer func() { _ = upstream.Close() }()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "ordo: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer func() { _ = client.Close() }()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	// A client may send its first bytes without waiting for the answer.
	if _, err := io.CopyN(upstream, buffered, int64(buffered.Reader.Buffered())); err != nil {
		return
	}
	splice.Join(client, upstream)
}
