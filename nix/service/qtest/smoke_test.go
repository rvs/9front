package qtest

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bvflab/internal/expect"
	"bvflab/internal/qemu"
)

// batchFail is how glenda's smoke script says it failed.
var batchFail = regexp.MustCompile(`BATCH-FAIL[^\r\n]*[\r\n]`)

// smokes are the kernels that the CI boots on the complete root of
// their architecture: the plain one and the one that waits for its CPUs
// are different kernels.
var smokes = []struct {
	arch    string
	kernels []string
}{
	{"386", []string{"9pc"}},
	{"amd64", []string{"9pc64", "9pc64cpuwait"}},
	{"arm64", []string{"9qemu"}},
	{"riscv64", []string{rva23, rva23cpuwait}},
}

// TestSmoke boots each kernel on its own copy of the complete root, and
// cpurc runs glenda's smoke script, which compiles and runs the smoke
// test once the network is up.  It passes at BATCH-PASS.
func TestSmoke(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	// A -run that names a kernel that is not here would pass with
	// nothing booted.
	t.Cleanup(func() {
		if ran.Load() == 0 {
			t.Error("-run selects none of the smoke tests")
		}
	})
	for _, s := range smokes {
		t.Run(s.arch, func(t *testing.T) {
			t.Parallel()
			for _, kernel := range s.kernels {
				t.Run(kernel, func(t *testing.T) {
					t.Parallel()
					ran.Add(1)
					smoke(t, s.arch, kernel)
				})
			}
		})
	}
}

func smoke(t *testing.T, arch, kernel string) {
	if *roots == "" {
		need(t, "no complete roots: give -roots or set QTEST_ROOTS")
	}
	tarball := filepath.Join(*roots, "root-"+arch+".tar.gz")
	needfile(t, tarball)
	usable(t, arch, false)
	dir := t.TempDir()
	if out, err := exec.Command("tar", "-xf", tarball, "-C", dir).CombinedOutput(); err != nil {
		t.Fatalf("tar -xf %s: %v: %s", tarball, err, strings.TrimSpace(string(out)))
	}
	if err := os.MkdirAll(filepath.Join(dir, "cfg/9"), 0755); err != nil {
		t.Fatal(err)
	}
	start := "/usr/glenda/bin/rc/smoke && echo BATCH-PASS || echo BATCH-FAIL\n"
	if err := os.WriteFile(filepath.Join(dir, "cfg/9/cpustart"), []byte(start), 0644); err != nil {
		t.Fatal(err)
	}
	b := qemu.Boot{
		Arch:    arch,
		Kernel:  filepath.Join(dir, arch, kernel),
		Root:    dir,
		Nvram:   filepath.Join(dir, ".github/ci/cpu.nvram"),
		Service: "cpu",
		Binary:  qemubin(arch),
	}
	if _, err := os.Stat(b.Kernel); err != nil {
		t.Fatal(err)
	}
	vm := run(t, func(name, dir string, log io.Writer) (*qemu.VM, error) {
		b.Name, b.Dir, b.Log = name, dir, log
		return b.Start(t.Context())
	})
	vm.Timeout = 10 * time.Minute
	vm.Fail = append(vm.Fail, batchFail)
	expect.NewC(t, vm.Session).Want("BATCH-PASS")
}
