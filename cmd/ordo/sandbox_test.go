package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSandboxRunsPodmanWithTheReachOfAJob(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	fake := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + log + "\nfor a; do case $a in *:/services/model:ro) test -S \"${a%%:*}/socket\" || exit 1 ;; esac; done\necho ran\nexit 7\n"
	if err := os.WriteFile(filepath.Join(dir, "podman"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	var out bytes.Buffer
	err := run(context.Background(), []string{"sandbox", "--job", `{"network":{"allow":["pypi.org"]},"services":{"model":8317}}`, "--service", "model=127.0.0.1:1", "--", "--rm", "image", "--flag"}, &out)
	if exit, ok := errors.AsType[*exitError](err); !ok || exit.status != 7 || out.String() != "ran\n" {
		t.Fatalf("sandbox must pass on what podman run prints and exits with: %q, %v", out.String(), err)
	}
	data, _ := os.ReadFile(log)
	argv := strings.Split(strings.TrimSpace(string(data)), "\n")
	exe, _ := os.Executable()
	init := slices.Index(argv, "--init-path")
	if !slices.Equal(argv[:3], []string{"--remote=false", "run", "--network=none"}) || init < 0 || argv[init+1] != exe ||
		!slices.Contains(argv, `ORDO_INIT={"ports":{"3128":"/run/ordo-proxy/socket","8317":"/services/model/socket"}}`) || !slices.Equal(argv[len(argv)-3:], []string{"--rm", "image", "--flag"}) {
		t.Fatalf("podman argv %q", argv)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "*")); len(left) != 0 {
		t.Fatalf("sockets outlived the container: %q", left)
	}
	for name, args := range map[string][]string{
		"a field beyond reach":       {"--job", `{"image":"x"}`, "--", "image"},
		"a service without address":  {"--job", `{"services":{"model":8317}}`, "--", "image"},
		"an address without service": {"--service", "model=127.0.0.1:1", "--", "image"},
		"an address without a port":  {"--job", `{"services":{"model":8317}}`, "--service", "model=localhost", "--", "image"},
	} {
		if exit, ok := errors.AsType[*exitError](run(context.Background(), append([]string{"sandbox"}, args...), &out)); !ok || exit.status != exitRunFailed {
			t.Fatalf("accepted %s", name)
		}
	}
}
