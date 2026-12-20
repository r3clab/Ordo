// Package guest is the part of Ordo that runs inside a task's container, as its init.
package guest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"syscall"

	"github.com/r3clab/Ordo/internal/splice"
)

// Every exec that changes AppArmor or SELinux profile clears ADDR_NO_RANDOMIZE, and Podman and crun
// each run under their own profile on Ubuntu, so only a process inside the container keeps it. Ordo's
// own binary is that process: Podman mounts it as the container's init, which disables ASLR and execs
// the task. crun applies only a personality's domain, never its flags.
const NoRandomize = 0x0040000

// InitName is the basename Podman runs --init-path as, at /run/podman-init.
const InitName = "podman-init"

// BridgeName is what the init calls the copy of itself that serves the task's loopback ports.
const BridgeName = "ordo-bridge"

// Env carries a Config through podman run to the init, which keeps it out of the task's environment.
const Env = "ORDO_INIT"

// Config is what the init does before it becomes the task.
type Config struct {
	DisableASLR bool `json:"disable_aslr,omitempty"`
	// Ports connects loopback ports to Unix sockets mounted into the container, which lets a task
	// without a network reach a service at an ordinary address.
	Ports map[int]string `json:"ports,omitempty"`
}

// Init is the container's init; Podman passes it "--" and the task's argv. It execs the task, which
// so stays the container's first process, as it is without an init.
func Init(args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New("no command")
	}
	var c Config
	if err := json.Unmarshal([]byte(os.Getenv(Env)), &c); err != nil {
		return fmt.Errorf("%s: %w", Env, err)
	}
	if err := os.Unsetenv(Env); err != nil {
		return err
	}
	if err := c.bridge(); err != nil {
		return err
	}
	if c.DisableASLR {
		if _, _, errno := syscall.RawSyscall(syscall.SYS_PERSONALITY, NoRandomize, 0, 0); errno != 0 {
			return fmt.Errorf("disable ASLR: %w", errno)
		}
	}
	file, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(file, args, os.Environ())
}

// bridge opens the ports before the task starts, so the task never finds one closed, and hands them
// to a copy of the init, as the init itself is about to become the task. The copy takes a session of
// its own, where the signals a terminal sends the task do not reach it.
func (c Config) bridge() error {
	if len(c.Ports) == 0 {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe)
	cmd.Args = []string{BridgeName}
	for _, port := range slices.Sorted(maps.Keys(c.Ports)) {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return err
		}
		file, err := l.(*net.TCPListener).File()
		if err != nil {
			return err
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, file)
		cmd.Args = append(cmd.Args, c.Ports[port])
	}
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

// Bridge serves the listeners the init left from descriptor 3 on, each to the socket whose path has
// the same position in sockets.
func Bridge(sockets []string) error {
	failed := make(chan error)
	for i, socket := range sockets {
		l, err := net.FileListener(os.NewFile(uintptr(3+i), socket))
		if err != nil {
			return err
		}
		go func() { failed <- splice.Serve(l, "unix", socket) }()
	}
	return <-failed
}
