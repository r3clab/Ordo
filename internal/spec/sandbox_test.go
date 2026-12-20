package spec

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSandboxValidation(t *testing.T) {
	large := strings.Repeat("x", MaxValueBytes+1)
	for name, s := range map[string]Task{
		"allowed host":       {Sandbox: Sandbox{Network: Network{Allow: []string{"Example.com"}}}},
		"allowed URL":        {Sandbox: Sandbox{Network: Network{Allow: []string{"https://example.com"}}}},
		"allowed address":    {Sandbox: Sandbox{Network: Network{Allow: []string{"127.0.0.1"}}}},
		"allowed number":     {Sandbox: Sandbox{Network: Network{Allow: []string{"1"}}}},
		"allowed twice":      {Sandbox: Sandbox{Network: Network{Allow: []string{"example.com", "example.com"}}}},
		"open allowlist":     {Sandbox: Sandbox{Network: Network{Egress: true, Allow: []string{"example.com"}}}},
		"service name":       {Services: Services{"bad name": 8317}},
		"service port":       {Services: Services{"model": 80}},
		"proxy port":         {Services: Services{"model": ProxyPort}},
		"shared port":        {Services: Services{"model": 8317, "store": 8317}},
		"portless service":   {Services: Services{"model": 0}},
		"env name":           {Sandbox: Sandbox{Env: map[string]string{"1X": ""}}},
		"env NUL":            {Sandbox: Sandbox{Env: map[string]string{"X": "\x00"}}},
		"env size":           {Sandbox: Sandbox{Env: map[string]string{"X": large}}},
		"reserved env":       {Sandbox: Sandbox{Env: map[string]string{"NVIDIA_VISIBLE_DEVICES": "all"}}},
		"reserved secret":    {Secrets: []string{"NVIDIA_DRIVER_CAPABILITIES"}},
		"secret name":        {Secrets: []string{"1X"}},
		"repeated secret":    {Secrets: []string{"TOKEN", "TOKEN"}},
		"empty entrypoint":   {Command: Command{Entrypoint: []string{}}},
		"entrypoint command": {Command: Command{Entrypoint: []string{"", "x"}}},
		"relative workdir":   {Command: Command{Workdir: "work"}},
		"unclean workdir":    {Command: Command{Workdir: "/work/"}},
	} {
		s.Resources = Resources{Cores: 1, MemoryMiB: 128}
		if err := s.Validate(); err == nil {
			t.Fatalf("%s: accepted invalid sandbox", name)
		}
	}
	s := Task{Resources: Resources{Cores: 1, MemoryMiB: 128}, Sandbox: Sandbox{Network: Network{Allow: []string{"pypi.org", "files.pythonhosted.org"}}, Env: map[string]string{"A": "x=y"}}, Secrets: []string{"TOKEN", "OTHER"}, Services: Services{"model": 8317, "store": 9000}, Command: Command{Entrypoint: []string{"wrap", ""}, Workdir: "/work"}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkJSON(t *testing.T) {
	for text, want := range map[string]Network{
		`"none"`:                 {},
		`"egress"`:               {Egress: true},
		`{"allow":["pypi.org"]}`: {Allow: []string{"pypi.org"}},
	} {
		var n Network
		if err := json.Unmarshal([]byte(text), &n); err != nil || n.Egress != want.Egress || !slices.Equal(n.Allow, want.Allow) {
			t.Fatalf("%s decoded to %+v: %v", text, n, err)
		}
		if data, _ := json.Marshal(n); string(data) != text {
			t.Fatalf("%+v encoded to %s, not %s", n, data, text)
		}
	}
	for _, text := range []string{`"host"`, `""`, `{"allow":[]}`, `{}`, `{"allow":["pypi.org"],"deny":[]}`, `["pypi.org"]`, `true`} {
		if json.Unmarshal([]byte(text), new(Network)) == nil {
			t.Fatalf("decoded %s", text)
		}
	}
	if data, _ := json.Marshal(Sandbox{}); string(data) != `{}` {
		t.Fatalf("a closed network changes the identity of a job that names none: %s", data)
	}
}

func TestNetworkAllows(t *testing.T) {
	n := Network{Allow: []string{"example.com"}}
	for host, want := range map[string]bool{"example.com": true, "EXAMPLE.com.": true, "api.example.com": true, "notexample.com": false, "example.com.evil.org": false, "": false} {
		if n.Allows(host) != want {
			t.Fatalf("allowlist reaches %q: %v", host, !want)
		}
	}
	if (Network{}).Allows("example.com") || !(Network{Egress: true}).Allows("example.com") {
		t.Fatal("a network without an allowlist reaches all or nothing")
	}
}

func TestServicesReadStateFromBeforePorts(t *testing.T) {
	var s Services
	if err := json.Unmarshal([]byte(`["model"]`), &s); err != nil || len(s) != 1 || s.Validate() == nil {
		t.Fatalf("a list of names decoded to %v: %v", s, err)
	}
	if err := json.Unmarshal([]byte(`{"model":8317}`), &s); err != nil || s["model"] != 8317 {
		t.Fatalf("ports decoded to %v: %v", s, err)
	}
}

func TestSecretValues(t *testing.T) {
	for name, value := range map[string]string{"empty": "", "oversize": strings.Repeat("x", MaxSecretBytes+1)} {
		if CheckSecret("TOKEN", value) == nil {
			t.Fatalf("accepted a %s secret", name)
		}
	}
	if CheckSecret("NVIDIA_DRIVER_CAPABILITIES", "x") == nil || CheckSecret("1X", "x") == nil {
		t.Fatal("accepted an invalid secret name")
	}
	for _, value := range []string{"a b=c", "x", "a\nb\r", "a\x00b", strings.Repeat("x", MaxSecretBytes)} {
		if err := CheckSecret("TOKEN", value); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNormalizeSortsTags(t *testing.T) {
	tags := Task{Tags: []string{"l40s", "fast"}}.Normalize().Tags
	if !slices.Equal(tags, []string{"fast", "l40s"}) {
		t.Fatal("tag order changes job identity", tags)
	}
}

func TestGPUIdentifiers(t *testing.T) {
	if !ValidGPUSet([]string{"GPU-11111111-1111-1111-1111-111111111111"}) {
		t.Fatal("rejected a full GPU UUID")
	}
	for _, ids := range [][]string{{"all"}, {"0"}, {"MIG-example"}, {"GPU-11111111-1111-1111-1111-111111111111", "GPU-11111111-1111-1111-1111-111111111111"}} {
		if ValidGPUSet(ids) {
			t.Fatal("unsafe GPU pool", ids)
		}
	}
}
