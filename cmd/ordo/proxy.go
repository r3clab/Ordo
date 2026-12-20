package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"

	"github.com/r3clab/Ordo/internal/proxy"
	"github.com/r3clab/Ordo/internal/spec"
	"github.com/r3clab/Ordo/internal/splice"
)

// serveProxy is a worker's proxy for one attempt, which systemd holds the attempt's launch for until
// the socket is bound.
func serveProxy(ctx context.Context, socket string, allow []string) error {
	l, err := splice.Listen(filepath.Dir(socket))
	if err != nil {
		return err
	}
	failed := make(chan error, 1)
	go func() { failed <- proxy.Serve(l, spec.Network{Allow: allow}) }()
	if address := os.Getenv("NOTIFY_SOCKET"); address != "" {
		conn, err := net.Dial("unixgram", address)
		if err != nil {
			return err
		}
		_, err = conn.Write([]byte("READY=1"))
		if err = errors.Join(err, conn.Close()); err != nil {
			return err
		}
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		return err
	}
}
