package podman

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/r3clab/Ordo/internal/guest"
	"github.com/r3clab/Ordo/internal/pool"
	"github.com/r3clab/Ordo/internal/spec"
)

func TestRunArgv(t *testing.T) {
	r := Run{Attempt: "a1", Server: "s1", Image: "sha256:" + strings.Repeat("a", 64), Command: spec.Command{Args: []string{"argument with spaces", "$(not-a-shell)"}}, Allocation: pool.Allocation{CPUs: []int{0, 64}, MemoryMiB: 128}, Outputs: "/w/runs/a1/outputs"}
	want := []string{
		"run", "--detach", "--pull=never", "--name", "ordo-a1",
		"--label", "io.r3clab.ordo.attempt=a1", "--label", "io.r3clab.ordo.server=s1",
		"--cpuset-cpus", "0,64", "--memory", "134217728", "--memory-swap", "134217728",
		"--image-volume=ignore", "--log-driver=k8s-file", "--ulimit=core=0", "--network=none",
		"--volume", "/w/runs/a1/outputs:/outputs:rw",
		"--", r.Image, "argument with spaces", "$(not-a-shell)",
	}
	if got := r.Argv(); !slices.Equal(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}

	r.Env = map[string]string{"B": "2", "A": "1", "HTTP_PROXY": "http://task"}
	r.Link = Link{Network: spec.Network{Allow: []string{"pypi.org"}}, Services: map[string]Service{"model": {Dir: "/w/services/model", Port: 8317}}, Proxy: "/w/runs/a1/proxy", Init: "/w/init/d"}
	r.Inputs = map[string]string{"data": "/w/trees/h"}
	r.GPUs = []string{"GPU-11111111-1111-1111-1111-111111111111"}
	r.CDISpecDir = "/w/cdi"
	r.Secrets = []string{"TOKEN"}
	r.Timeout = 70
	r.Entrypoint = []string{"wrap", "--flag", `"quoted"`}
	r.Workdir = "/work"
	r.Seccomp = "/w/seccomp/d.json"
	got := r.Argv()
	if !slices.Equal(got[:2], []string{"--cdi-spec-dir", "/w/cdi"}) {
		t.Fatalf("CDI directory must be a global flag: %q", got)
	}
	for _, want := range [][]string{
		{"--timeout", "70", "--env", "A=1", "--env", "B=2", "--env", "HTTP_PROXY=http://task", "--entrypoint", `["wrap","--flag","\"quoted\""]`, "--workdir", "/work", "--image-volume=ignore"},
		{"--network=none", "--volume", "/w/services/model:/services/model:ro", "--volume", "/w/runs/a1/proxy:/run/ordo-proxy:ro", "--env", "HTTP_PROXY=http://127.0.0.1:3128", "--env", "HTTPS_PROXY=http://127.0.0.1:3128", "--env", "http_proxy=http://127.0.0.1:3128", "--env", "https_proxy=http://127.0.0.1:3128", "--env", "NO_PROXY=127.0.0.1,localhost", "--env", "no_proxy=127.0.0.1,localhost"},
		{"--init", "--init-path", "/w/init/d", "--env", `ORDO_INIT={"disable_aslr":true,"ports":{"3128":"/run/ordo-proxy/socket","8317":"/services/model/socket"}}`, "--security-opt", "seccomp=/w/seccomp/d.json", "--volume", "/w/trees/h:/inputs/data:ro", "--volume", "/w/runs/a1/outputs:/outputs:rw"},
		{"--device", "nvidia.com/gpu=GPU-11111111-1111-1111-1111-111111111111", "--env", "NVIDIA_VISIBLE_DEVICES=void", "--secret", "ordo-a1-TOKEN,type=mount,target=/run/secrets/TOKEN", "--"},
	} {
		start := slices.Index(got, want[0])
		if start < 0 || !slices.Equal(got[start:start+len(want)], want) {
			t.Fatalf("argv %q lacks %q", got, want)
		}
	}
}

func TestParsePSAcceptsBothTimeFormats(t *testing.T) {
	data := `[{"Id":"x","State":"running","Labels":{"io.r3clab.ordo.attempt":"a1","io.r3clab.ordo.server":"s1"},"Created":1700000000,"StartedAt":1700000005},
	{"Id":"y","State":"created","Labels":null,"Created":"2026-01-01T00:00:00Z","StartedAt":0}]`
	containers, err := ParsePS([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if c := containers[0]; c.Attempt() != "a1" || c.Server() != "s1" || !c.StartedAt.Equal(time.Unix(1700000005, 0)) {
		t.Fatalf("first container %+v", c)
	}
	if c := containers[1]; !c.StartedAt.IsZero() || c.Created.Year() != 2026 || c.Attempt() != "" {
		t.Fatalf("second container %+v", c)
	}
}

func TestCheckInfo(t *testing.T) {
	good := `{"host":{"os":"linux","cgroupVersion":"v2","cgroupControllers":["cpuset","memory","pids"],"security":{"rootless":true}}}`
	if err := CheckInfo([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"host":{"os":"linux","cgroupVersion":"v2","cgroupControllers":["cpuset","memory"],"security":{"rootless":false}}}`,
		`{"host":{"os":"linux","cgroupVersion":"v1","cgroupControllers":["cpuset","memory"],"security":{"rootless":true}}}`,
		`{"host":{"os":"linux","cgroupVersion":"v2","cgroupControllers":["memory"],"security":{"rootless":true}}}`,
	} {
		if err := CheckInfo([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestLinkArgs(t *testing.T) {
	if got := (Link{Network: spec.Network{Egress: true}, Init: "/init"}).Args(guest.Config{}); !slices.Equal(got, []string{"--network=pasta"}) {
		t.Fatalf("an open network without services needs no init: %q", got)
	}
	got := Link{Services: map[string]Service{"model": {Dir: "/s/model", Port: 8317}}, Init: "/init"}.Args(guest.Config{})
	want := []string{"--network=none", "--volume", "/s/model:/services/model:ro", "--init", "--init-path", "/init", "--env", `ORDO_INIT={"ports":{"8317":"/services/model/socket"}}`}
	if !slices.Equal(got, want) {
		t.Fatalf("link = %q, want %q", got, want)
	}
}
