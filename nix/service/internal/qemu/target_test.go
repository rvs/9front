package qemu

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bvflab/internal/boot"
	"bvflab/internal/console"
)

// scripted writes a qemu that finds the kernel, the root and the kernel's
// command line in its arguments and then runs body.
func scripted(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "qemu-scripted")
	script := `#!/bin/sh
kernel= root= nvram= append=
while [ $# -gt 0 ]; do
	case $1 in
	-kernel) kernel=$2; shift ;;
	-append) append=$2; shift ;;
	-fsdev) root=${2#*path=}; root=${root%%,*}; shift ;;
	-drive) nvram=${2#file=}; nvram=${nvram%%,*}; shift ;;
	esac
	shift
done
` + body
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// tarball makes a gzipped tarball of files, as the CI makes a root.
func tarball(t *testing.T, files ...string) string {
	t.Helper()
	src := t.TempDir()
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "root.tar.gz")
	if b, err := exec.Command("tar", "-c", "-z", "-f", out, "-C", src, ".").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v: %s", err, b)
	}
	return out
}

func target(t *testing.T, body string, root string) *Target {
	t.Helper()
	return &Target{
		Boot:    Boot{Arch: "riscv64", Binary: scripted(t, body), Accel: "tcg"},
		Root:    root,
		Dir:     t.TempDir(),
		Timeout: 10 * time.Second,
		Linger:  50 * time.Millisecond,
	}
}

func text(r boot.Report) string {
	var s []string
	for _, l := range r.Lines {
		s = append(s, l.Text)
	}
	return strings.Join(s, "|")
}

const prompt = `printf '%% '; exec sleep 30`

func TestTargetBootsTheJobsKernelOnTheTargetsRoot(t *testing.T) {
	tr := target(t, `echo "OpenSBI"; echo "kernel $(cat $kernel)"; echo "root $(cd $root && ls -A | tr '\n' ' ')"; echo "nvram ${nvram#$root/}"
`+prompt, tarball(t, "rc/lib", ".github/ci/cpu.nvram"))
	r, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("KERNEL")})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != console.Pass || !r.Healthy {
		t.Fatalf("verdict %v (%s), healthy %v: %s", r.Verdict, r.Reason, r.Healthy, text(r))
	}
	for _, want := range []string{"kernel KERNEL", "root .github rc ", "nvram .github/ci/cpu.nvram"} {
		if !strings.Contains(text(r), want) {
			t.Errorf("console lacks %q: %s", want, text(r))
		}
	}
	// the files of the job are gone, and the process with them
	if ents, _ := os.ReadDir(tr.Dir); len(ents) != 0 {
		t.Errorf("left in Dir: %v", ents)
	}
}

func TestTargetGivesTheKernelTheJobsCommandLine(t *testing.T) {
	tr := target(t, `echo "args $append"; `+prompt, t.TempDir())
	for _, c := range []struct{ args, want string }{
		{"", "args console=0 user=glenda service=terminal nobootprompt=virtio9p nvram=/dev/sdF0/data|"},
		{"console=0 service=cpu", "args console=0 service=cpu|"},
	} {
		r, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K"), BootArgs: c.args})
		if err != nil || r.Verdict != console.Pass {
			t.Fatalf("%v, %+v", err, r.Result)
		}
		if !strings.Contains(text(r), c.want) {
			t.Errorf("console lacks %q: %s", c.want, text(r))
		}
	}
}

func TestTargetUsesADirectoryRootInPlace(t *testing.T) {
	root := t.TempDir()
	tr := target(t, `echo "root $root"; `+prompt, root)
	r, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("%v, %+v", err, r.Result)
	}
	if !strings.Contains(text(r), "root "+root+"|") {
		t.Errorf("console: %s", text(r))
	}
}

func TestTargetTakesTheJobsUserlandAsItsRoot(t *testing.T) {
	tr := target(t, `echo "root $(cd $root && ls -A | tr '\n' ' ')"; `+prompt, "/nonexistent")
	tgz, err := os.ReadFile(tarball(t, "marker"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K"), Userland: tgz})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("%v, %+v", err, r.Result)
	}
	if !strings.Contains(text(r), "root marker |") {
		t.Errorf("console: %s", text(r))
	}
}

func TestTargetJudgesByItsOwnAndTheJobsMarkers(t *testing.T) {
	tr := target(t, `echo "Plan 9"; echo "all tests passed"; exec sleep 30`, t.TempDir())
	tr.Pass = []*regexp.Regexp{regexp.MustCompile(`tests passed`)}
	r, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil || r.Verdict != console.Pass {
		t.Fatalf("target's marker: %v, %+v", err, r.Result)
	}
	job := boot.Job{Nonce: "n", Kernel: []byte("K"), Fail: []*regexp.Regexp{regexp.MustCompile(`passed`)}}
	if r, err = boot.Run(t.Context(), tr, job); err != nil || r.Verdict != console.Fail {
		t.Fatalf("job's marker: %v, %+v", err, r.Result)
	}
}

func TestTargetPanicFailsTheKernelAndSilenceIsTheLabs(t *testing.T) {
	r, err := boot.Run(t.Context(), target(t, `echo "Plan 9"; echo "panic: no root"; exec sleep 30`, t.TempDir()), boot.Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil || r.Verdict != console.Fail || !strings.Contains(r.Reason, "panic: no root") {
		t.Errorf("panic: %v, %+v", err, r.Result)
	}
	tr := target(t, `exec sleep 30`, t.TempDir())
	tr.Timeout = 300 * time.Millisecond
	r, err = boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil || r.Verdict != console.Infra {
		t.Errorf("silence: %v, %+v", err, r.Result)
	}
}

func TestTargetQemuThatFailsIsAnError(t *testing.T) {
	tr := target(t, `echo "qemu-system: -drive file=$nvram: could not open" >&2; exit 1`, t.TempDir())
	r, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")})
	if err == nil || !strings.Contains(err.Error(), "exit status 1") || !strings.Contains(err.Error(), "could not open") {
		t.Errorf("err = %v", err)
	}
	if r.Verdict != console.Infra {
		t.Errorf("verdict %v (%s)", r.Verdict, r.Reason)
	}
	// a guest that halts the machine is a qemu that ended well
	tr = target(t, `echo "Plan 9"; echo halted`, t.TempDir())
	r, err = boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")})
	if err != nil || r.Verdict != console.Fail || !strings.Contains(r.Reason, "closed its console") {
		t.Errorf("halt: %v, %+v", err, r.Result)
	}
}

func TestTargetCannotPrepare(t *testing.T) {
	tr := target(t, prompt, "")
	if _, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")}); err == nil || !strings.Contains(err.Error(), "no root") {
		t.Errorf("no root: %v", err)
	}
	tr = target(t, prompt, filepath.Join(t.TempDir(), "root.tar.gz"))
	if _, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")}); err == nil {
		t.Error("a root that is not there")
	}
	tr = target(t, prompt, t.TempDir())
	tr.Boot.Arch = "vax"
	if _, err := boot.Run(t.Context(), tr, boot.Job{Nonce: "n", Kernel: []byte("K")}); err == nil || !strings.Contains(err.Error(), "architecture") {
		t.Errorf("no architecture: %v", err)
	}
	if ents, _ := os.ReadDir(tr.Dir); len(ents) != 0 {
		t.Errorf("left in Dir: %v", ents)
	}
}

func TestTargetRecover(t *testing.T) {
	tr := target(t, prompt, t.TempDir())
	if ok, why := tr.Recover(t.Context()); !ok {
		t.Errorf("recover: %s", why)
	}
	tr.Boot.Binary = filepath.Join(t.TempDir(), "qemu-nothere")
	if ok, _ := tr.Recover(t.Context()); ok {
		t.Error("a qemu that is not there is ready")
	}
}
