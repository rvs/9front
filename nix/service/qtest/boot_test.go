package qtest

import (
	"encoding/json"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nixboot "nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/console"
	"nixy/internal/qemu"
	"nixy/internal/target"
)

// bootroot returns what a test of nixy boot boots: the tarball of the
// complete root of riscv64 that the CI packs, and its kernel.  The tests
// that use it are skipped without -roots, strict or not, since the CI's
// step that runs every test but TestSmoke has no roots to give.
func bootroot(t *testing.T) (tarball string, kernel []byte) {
	t.Helper()
	if *roots == "" {
		t.Skip("no complete roots: give -roots or set QTEST_ROOTS")
	}
	tarball = filepath.Join(*roots, "root-riscv64.tar.gz")
	needfile(t, tarball)
	usable(t, "riscv64", false)
	kernel, err := exec.Command("tar", "-x", "-z", "-O", "-f", tarball, "./riscv64/"+rva23).Output()
	if err != nil {
		t.Fatalf("the kernel of %s: %v", tarball, err)
	}
	return tarball, kernel
}

// TestBootTarget is nixy boot on a QEMU target: the kernel of the
// complete root, which is given to the target as it is, a tarball that
// each job unpacks anew, boots to the shell's prompt.
func TestBootTarget(t *testing.T) {
	t.Parallel()
	tarball, kernel := bootroot(t)
	tg := &qemu.Target{
		Boot:    qemu.Boot{Arch: "riscv64", Binary: qemubin("riscv64")},
		Root:    tarball,
		Dir:     t.TempDir(),
		Timeout: 5 * time.Minute,
	}
	slot(t)
	r, err := nixboot.Run(t.Context(), tg, nixboot.Job{Nonce: "qtest", Kernel: kernel})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Pass || !r.Healthy {
		var tail []string
		for _, l := range r.Lines[max(0, len(r.Lines)-20):] {
			tail = append(tail, l.Text)
		}
		t.Fatalf("verdict %v: %s\n%s", r.Verdict, r.Reason, strings.Join(tail, "\n"))
	}
	t.Logf("booted in %v", r.Duration.Round(time.Second))
}

// TestBootTargetFromTheConfiguration is the same boot, of the target that
// a configuration names: what nixy boot -target does.
func TestBootTargetFromTheConfiguration(t *testing.T) {
	t.Parallel()
	tarball, kernel := bootroot(t)
	stanza, err := json.Marshal(map[string]any{"targets": map[string]any{"vm": map[string]any{
		"style": "qemu", "arch": "riscv64", "binary": qemubin("riscv64"), "root": tarball,
		"dir": t.TempDir(), "timeout": "5m"}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.ParseLocal(stanza)
	if err != nil {
		t.Fatal(err)
	}
	tg, err := target.Find(cfg, "vm", nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	runner, closeIt, err := tg.Open(false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeIt()
	slot(t)
	r, err := runner.Run(t.Context(), nixboot.Job{Nonce: "qtest", Kernel: kernel})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Pass || !r.Healthy {
		t.Fatalf("verdict %v: %s", r.Verdict, r.Reason)
	}
	t.Logf("booted in %v", r.Duration.Round(time.Second))
}
