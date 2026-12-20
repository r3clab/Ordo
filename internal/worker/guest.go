package worker

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/r3clab/Ordo/internal/content"
	"github.com/r3clab/Ordo/internal/guest"
	"github.com/r3clab/Ordo/internal/spec"
)

// defaultSeccomp is Podman's default profile from go.podman.io/common v0.70.0, for Podman builds that
// compile theirs in and report no profile file.
//
//go:embed seccomp.json
var defaultSeccomp []byte

// guestFiles are the copies of Ordo's executable and of a seccomp profile that a launch mounts.
type guestFiles struct{ init, seccomp string }

func needsInit(s spec.Spec) bool {
	return s.DisableASLR || len(s.Services) > 0 || len(s.Network.Allow) > 0
}

var self = sync.OnceValues(func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
})

// guestFiles installs what s mounts: Ordo's executable, which is the init of a task with ports to
// serve or ASLR to lose and the proxy of one with an allowlist, and for the loss of ASLR a seccomp
// profile. The executable is world-executable, as a task may run as an image user that the worker's
// UID maps elsewhere.
func (h *Host) guestFiles(ctx context.Context, s spec.Spec) (guestFiles, error) {
	if !needsInit(s) {
		return guestFiles{}, nil
	}
	h.install.Lock()
	defer h.install.Unlock()
	digest, err := self()
	if err != nil {
		return guestFiles{}, err
	}
	files := guestFiles{init: h.initPath(digest)}
	if info, err := os.Stat(files.init); err != nil || info.Mode().Perm() != 0o755 {
		exe, err := os.Executable()
		if err != nil {
			return guestFiles{}, err
		}
		if err := install(files.init, 0o755, func(w io.Writer) error { return copyFrom(w, exe) }); err != nil {
			return guestFiles{}, err
		}
	}
	if !s.DisableASLR {
		return files, nil
	}
	profile, err := h.seccompProfile(ctx)
	if err != nil {
		return guestFiles{}, err
	}
	sum := sha256.Sum256(profile)
	files.seccomp = h.seccompPath(hex.EncodeToString(sum[:]))
	if _, err := os.Stat(files.seccomp); err != nil {
		if err := install(files.seccomp, 0o600, func(w io.Writer) error { _, err := w.Write(profile); return err }); err != nil {
			return guestFiles{}, err
		}
	}
	return files, nil
}

// seccompProfile extends the profile Podman would apply with personality(ADDR_NO_RANDOMIZE) alone.
func (h *Host) seccompProfile(ctx context.Context) ([]byte, error) {
	out, err := h.output(ctx, "podman --remote=false info --format '{{.Host.Security.SECCOMPProfilePath}}'", nil)
	if err != nil {
		return nil, err
	}
	base := defaultSeccomp
	if file := strings.TrimSpace(string(out)); file != "" {
		if base, err = os.ReadFile(file); err != nil {
			return nil, err
		}
	}
	var profile map[string]any
	if err := json.Unmarshal(base, &profile); err != nil {
		return nil, fmt.Errorf("seccomp profile: %w", err)
	}
	syscalls, _ := profile["syscalls"].([]any)
	profile["syscalls"] = append(syscalls, map[string]any{"names": []string{"personality"}, "action": "SCMP_ACT_ALLOW", "args": []map[string]any{{"index": 0, "value": guest.NoRandomize, "op": "SCMP_CMP_EQ"}}})
	return json.Marshal(profile)
}

func install(dest string, mode os.FileMode, write func(io.Writer) error) error {
	if err := os.MkdirAll(path.Dir(dest), 0o700); err != nil {
		return err
	}
	if err := content.WriteAtomic(dest, write); err != nil {
		return err
	}
	return os.Chmod(dest, mode)
}

func copyFrom(w io.Writer, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(w, f)
	return err
}
