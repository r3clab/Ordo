package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/r3clab/Ordo/internal/guest"
	"github.com/r3clab/Ordo/internal/podman"
	"github.com/r3clab/Ordo/internal/proxy"
	"github.com/r3clab/Ordo/internal/server"
	"github.com/r3clab/Ordo/internal/spec"
	"github.com/r3clab/Ordo/internal/splice"
)

const sandboxUsage = "Usage: ordo sandbox [--job JSON] [--service NAME=HOST:PORT]... -- PODMAN_RUN_ARG...\n\nRuns podman run here, in the foreground, with the reach a step of a job has: --job gives network and\nservices as a line of ordo submit does, and --service gives a service the address that the server\nconfig would. It needs no server, and its terminal stays the container's.\n\nExits with the status podman run exits with, or 125 if sandbox itself failed."

// reach is the part of a step that decides what its container reaches.
type reach struct {
	Network  spec.Network  `json:"network,omitzero"`
	Services spec.Services `json:"services,omitempty"`
}

type addresses map[string]string

func (a addresses) String() string { return fmt.Sprint(map[string]string(a)) }

func (a addresses) Set(value string) error {
	name, address, ok := strings.Cut(value, "=")
	if _, _, err := net.SplitHostPort(address); !ok || !spec.ValidName(name) || err != nil {
		return errors.New("want NAME=HOST:PORT")
	}
	a[name] = address
	return nil
}

func sandboxCommand(_ context.Context, args []string, out io.Writer) error {
	err := sandbox(args, out)
	if _, passed := errors.AsType[*exitError](err); err == nil || passed || errors.Is(err, flag.ErrHelp) {
		return err
	}
	return &exitError{exitRunFailed, err}
}

func sandbox(args []string, out io.Writer) error {
	f := newFlags("sandbox")
	job, services := "{}", addresses{}
	f.StringVar(&job, "job", job, "the step's network and services, as JSON")
	f.Var(services, "service", "the address of a service, as NAME=HOST:PORT")
	if err := parse(f, args, out, sandboxUsage); err != nil {
		return err
	}
	var r reach
	if err := server.DecodeJSON(strings.NewReader(job), &r); err != nil {
		return fmt.Errorf("--job takes network and services: %w", err)
	}
	if err := errors.Join(r.Network.Validate(), r.Services.Validate()); err != nil {
		return err
	}
	for name := range services {
		if _, ok := r.Services[name]; !ok {
			return fmt.Errorf("--job has no service %s", name)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// Podman mounts the file a link names, not the link.
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ordo-sandbox-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	link := podman.Link{Network: r.Network, Services: map[string]podman.Service{}, Init: exe}
	for name, port := range r.Services {
		address, ok := services[name]
		if !ok {
			return fmt.Errorf("service %s needs --service %s=HOST:PORT", name, name)
		}
		link.Services[name] = podman.Service{Dir: filepath.Join(dir, "services", name), Port: port}
		l, err := splice.Listen(link.Services[name].Dir)
		if err != nil {
			return err
		}
		go func() { _ = splice.Serve(l, "tcp", address) }()
	}
	if len(r.Network.Allow) > 0 {
		link.Proxy = filepath.Join(dir, "proxy")
		l, err := splice.Listen(link.Proxy)
		if err != nil {
			return err
		}
		go func() { _ = proxy.Serve(l, r.Network) }()
	}
	cmd := exec.Command("podman", "--remote=false", "run")
	cmd.Args = append(append(cmd.Args, link.Args(guest.Config{})...), f.Args()...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, os.Stderr
	// A terminal's interrupt reaches podman run by itself, as it shares this process group.
	passed := make(chan os.Signal, 1)
	signal.Notify(passed, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(passed)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		for sig := range passed {
			_ = cmd.Process.Signal(sig)
		}
	}()
	err = cmd.Wait()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		status := exit.ExitCode()
		if state, ok := exit.Sys().(syscall.WaitStatus); ok && state.Signaled() {
			status = 128 + int(state.Signal())
		}
		return &exitError{status, nil}
	}
	return err
}
