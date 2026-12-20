// Package splice joins byte streams, which is how a listener stands in for an address elsewhere.
package splice

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
)

// Serve gives each connection l accepts a connection of its own to address, until l fails.
func Serve(l net.Listener, network, address string) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer func() { _ = conn.Close() }()
			peer, err := net.Dial(network, address)
			if err != nil {
				fmt.Fprintln(os.Stderr, "ordo:", err)
				return
			}
			defer func() { _ = peer.Close() }()
			Join(conn, peer)
		}()
	}
}

// Join copies both ways until both sides have ended, and tells each side when the other has.
func Join(a, b net.Conn) {
	done := make(chan struct{})
	go func() {
		forward(a, b)
		close(done)
	}()
	forward(b, a)
	<-done
}

func forward(to, from net.Conn) {
	_, _ = io.Copy(to, from)
	if half, ok := to.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
		return
	}
	_ = to.Close()
}

// A Unix socket path holds 107 bytes before its terminator.
const maxPath = 107

// Listen binds the socket in dir that a container mounting dir reaches, for every user of the
// container, as a task may run as any of them. It replaces a socket that an earlier listener left.
func Listen(dir string) (net.Listener, error) {
	socket := filepath.Join(dir, "socket")
	if len(socket) > maxPath {
		return nil, fmt.Errorf("socket path %s is longer than %d bytes", socket, maxPath)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(socket, 0o666)
}
