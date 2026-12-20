package spec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Podman's env-file reader rejects lines over 64 KiB, and Linux rejects argv strings over 128 KiB.
const MaxValueBytes = 32 << 10

const (
	EnvNamePattern  = `^[A-Za-z_][A-Za-z0-9_]*$`
	EnvValuePattern = `^[^\x00]*$`
	// DomainPattern admits a lowercase host name, as resolvers compare names without regard to case, and
	// no address, whose last label would begin with a digit.
	DomainPattern = `^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`
)

const MaxDomainBytes = 253

// NVIDIA's container hooks read these variables to inject devices outside the GPU allocation.
const ReservedEnvPrefix = "NVIDIA_"

// ProxyPort is the loopback port where a task with an allowlist finds its HTTP proxy.
const ProxyPort = 3128

// A task that runs as its image's own user cannot bind a port below 1024, and Ordo's init runs as the task.
const (
	MinServicePort = 1024
	MaxServicePort = 65535
)

var (
	envName    = regexp.MustCompile(EnvNamePattern)
	envValue   = regexp.MustCompile(EnvValuePattern)
	domainName = regexp.MustCompile(DomainPattern)
)

var errNetwork = errors.New(`network must be "none", "egress" or {"allow": [HOST, ...]}`)

// Network is what a task reaches beyond its services: nothing, everything, or through an HTTP proxy
// only the hosts in Allow and their subdomains. Its JSON is "none", "egress" or {"allow": [...]}.
type Network struct {
	Egress bool
	Allow  []string
}

type allowlist struct {
	Allow []string `json:"allow"`
}

func (n Network) MarshalJSON() ([]byte, error) {
	switch {
	case len(n.Allow) > 0:
		return json.Marshal(allowlist{n.Allow})
	case n.Egress:
		return json.Marshal("egress")
	}
	return json.Marshal("none")
}

func (n *Network) UnmarshalJSON(data []byte) error {
	var mode string
	if json.Unmarshal(data, &mode) == nil {
		if mode != "none" && mode != "egress" {
			return errNetwork
		}
		*n = Network{Egress: mode == "egress"}
		return nil
	}
	var list allowlist
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&list) != nil || len(list.Allow) == 0 {
		return errNetwork
	}
	*n = Network{Allow: list.Allow}
	return nil
}

func (n Network) Validate() error {
	if n.Egress && len(n.Allow) > 0 {
		return errNetwork
	}
	for _, domain := range n.Allow {
		if len(domain) > MaxDomainBytes || !domainName.MatchString(domain) {
			return fmt.Errorf("network allows lowercase host names, and %q is not one", domain)
		}
	}
	if domain, dup := repeated(n.Allow); dup {
		return fmt.Errorf("network allows %s twice", domain)
	}
	return nil
}

// Allows reports whether the network reaches host, which an allowlist does for its entries and their
// subdomains.
func (n Network) Allows(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return n.Egress || slices.ContainsFunc(n.Allow, func(domain string) bool {
		return host == domain || strings.HasSuffix(host, "."+domain)
	})
}

// Services gives each service a task reaches the loopback port it has inside the container.
type Services map[string]int

// State written before services had ports lists their names, which then get no port and fail
// validation only when such a job is launched.
func (s *Services) UnmarshalJSON(data []byte) error {
	var names []string
	if json.Unmarshal(data, &names) == nil {
		*s = Services{}
		for _, name := range names {
			(*s)[name] = 0
		}
		return nil
	}
	return json.Unmarshal(data, (*map[string]int)(s))
}

func (s Services) Validate() error {
	taken := map[int]string{}
	for _, name := range slices.Sorted(maps.Keys(s)) {
		port := s[name]
		if !ValidName(name) {
			return fmt.Errorf("invalid service name %q", name)
		}
		if port < MinServicePort || port > MaxServicePort || port == ProxyPort {
			return fmt.Errorf("service %s needs a loopback port in %d..%d other than %d", name, MinServicePort, MaxServicePort, ProxyPort)
		}
		if other, ok := taken[port]; ok {
			return fmt.Errorf("services %s and %s share port %d", other, name, port)
		}
		taken[port] = name
	}
	return nil
}

type Sandbox struct {
	Env     map[string]string `json:"env,omitempty"`
	Network Network           `json:"network,omitzero"`
	// DisableASLR suits sanitizer runtimes that fail under the host's randomization; Podman's default
	// seccomp profile keeps a task from turning it off itself, so Ordo's init does it.
	DisableASLR bool `json:"disable_aslr,omitempty"`
}

func (s Sandbox) Validate() error {
	if err := s.Network.Validate(); err != nil {
		return err
	}
	for name, value := range s.Env {
		if err := checkVariable(name, value); err != nil {
			return err
		}
	}
	return nil
}

// Podman rejects secrets of 512000 bytes or more.
const MaxSecretBytes = 512000 - 1

func CheckSecret(name, value string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if value == "" || len(value) > MaxSecretBytes {
		return fmt.Errorf("secret %s must be 1..%d bytes", name, MaxSecretBytes)
	}
	return nil
}

func checkName(name string) error {
	if !envName.MatchString(name) {
		return fmt.Errorf("invalid environment variable name %q", name)
	}
	if strings.HasPrefix(name, ReservedEnvPrefix) {
		return fmt.Errorf("environment variable %s is reserved", name)
	}
	return nil
}

func checkVariable(name, value string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if len(value) > MaxValueBytes || !envValue.MatchString(value) {
		return fmt.Errorf("variable %s must be at most %d bytes without NUL", name, MaxValueBytes)
	}
	return nil
}
