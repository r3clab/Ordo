// Package podman builds the Podman commands Ordo runs on workers and parses their output.
package podman

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"

	"github.com/r3clab/Ordo/internal/guest"
	"github.com/r3clab/Ordo/internal/pool"
	"github.com/r3clab/Ordo/internal/spec"
)

const (
	AttemptLabel = "io.r3clab.ordo.attempt"
	ServerLabel  = "io.r3clab.ordo.server"
)

// proxyDir is where a container finds the socket of its network's proxy.
const proxyDir = "/run/ordo-proxy"

// Name derives the container name from the attempt, so a repeated launch cannot start a second container.
func Name(attempt string) string { return "ordo-" + attempt }

func SecretName(attempt, name string) string { return Name(attempt) + "-" + name }

// ProxyUnit names the systemd unit of an attempt's proxy, which outlives the worker's SSH session as
// the container does.
func ProxyUnit(attempt string) string { return "ordo-proxy-" + attempt }

// Service is where a container finds a service: the directory of its socket on the host, and the
// loopback port that reaches it in the container.
type Service struct {
	Dir  string
	Port int
}

// Link is what a container reaches beyond itself: its network, and the sockets on the host that
// Ordo's init, mounted from Init, connects loopback ports to.
type Link struct {
	Network  spec.Network
	Services map[string]Service
	// Proxy is the socket directory of the proxy that serves the network's allowlist.
	Proxy string
	Init  string
}

// Args are the flags of podman run that make the link, and that have the init do what config asks.
func (l Link) Args(config guest.Config) []string {
	network := "--network=none"
	if l.Network.Egress {
		network = "--network=pasta"
	}
	args := []string{network}
	config.Ports = map[int]string{}
	// A directory mount, unlike a socket file mount, sees the socket recreated by a reconnected SSH forward.
	for _, name := range slices.Sorted(maps.Keys(l.Services)) {
		service := l.Services[name]
		args = append(args, "--volume", service.Dir+":/services/"+name+":ro")
		config.Ports[service.Port] = "/services/" + name + "/socket"
	}
	if l.Proxy != "" {
		args = append(args, "--volume", l.Proxy+":"+proxyDir+":ro")
		config.Ports[spec.ProxyPort] = proxyDir + "/socket"
		address := "http://127.0.0.1:" + strconv.Itoa(spec.ProxyPort)
		for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			args = append(args, "--env", name+"="+address)
		}
		for _, name := range []string{"NO_PROXY", "no_proxy"} {
			args = append(args, "--env", name+"=127.0.0.1,localhost")
		}
	}
	if config.DisableASLR || len(config.Ports) > 0 {
		data, _ := json.Marshal(config)
		args = append(args, "--init", "--init-path", l.Init, "--env", guest.Env+"="+string(data))
	}
	return args
}

type Run struct {
	Attempt string
	Server  string
	Image   string
	spec.Command
	pool.Allocation
	Env        map[string]string
	Link       Link
	Inputs     map[string]string
	Outputs    string
	CDISpecDir string
	Secrets    []string
	Timeout    int64
	// Seccomp replaces Podman's seccomp profile with one under which the init can disable ASLR.
	Seccomp string
}

// Argv follows `podman --remote=false`; CDI's spec directory is a global flag, so it precedes `run`.
func (r Run) Argv() []string {
	memory := strconv.FormatInt(r.MemoryMiB*1024*1024, 10)
	var args []string
	if len(r.GPUs) > 0 {
		args = append(args, "--cdi-spec-dir", r.CDISpecDir)
	}
	args = append(args,
		"run", "--detach", "--pull=never", "--name", Name(r.Attempt),
		"--label", AttemptLabel+"="+r.Attempt, "--label", ServerLabel+"="+r.Server,
		"--cpuset-cpus", spec.FormatCPUs(r.CPUs), "--memory", memory, "--memory-swap", memory,
	)
	if r.Timeout > 0 {
		args = append(args, "--timeout", strconv.FormatInt(r.Timeout, 10))
	}
	for _, name := range slices.Sorted(maps.Keys(r.Env)) {
		args = append(args, "--env", name+"="+r.Env[name])
	}
	if len(r.Entrypoint) > 0 {
		entrypoint, _ := json.Marshal(r.Entrypoint)
		args = append(args, "--entrypoint", string(entrypoint))
	}
	if r.Workdir != "" {
		args = append(args, "--workdir", r.Workdir)
	}
	// Image VOLUMEs would add writable storage outside /outputs that outlives the container, and
	// k8s-file logs stay readable by podman logs whatever the host's journald keeps. core_pattern is
	// host-wide, so a dump would go to the host's crash handler, never to /outputs, and only delay the
	// task; the limit would otherwise be inherited from the worker's SSH session.
	args = append(args, "--image-volume=ignore", "--log-driver=k8s-file", "--ulimit=core=0")
	// The link follows the task's environment, whose variables of the same names it replaces.
	args = append(args, r.Link.Args(guest.Config{DisableASLR: r.Seccomp != ""})...)
	if r.Seccomp != "" {
		args = append(args, "--security-opt", "seccomp="+r.Seccomp)
	}
	for _, name := range slices.Sorted(maps.Keys(r.Inputs)) {
		args = append(args, "--volume", r.Inputs[name]+":/inputs/"+name+":ro")
	}
	args = append(args, "--volume", r.Outputs+":/outputs:rw")
	for _, id := range r.GPUs {
		args = append(args, "--device", "nvidia.com/gpu="+id)
	}
	if len(r.GPUs) > 0 {
		args = append(args, "--env", "NVIDIA_VISIBLE_DEVICES=void")
	}
	for _, name := range r.Secrets {
		args = append(args, "--secret", SecretName(r.Attempt, name)+",type=mount,target=/run/secrets/"+name)
	}
	args = append(args, "--", r.Image)
	return append(args, r.Args...)
}
