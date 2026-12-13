package qtest

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bvflab/internal/expect"
	"bvflab/internal/qemu"
)

var rootfs = flag.String("rootfs", os.Getenv("QTEST_ROOTFS"), "the complete root that the CI packs, root-riscv64.tar.gz, for TestSmoke")

// batchFail is how glenda's smoke script says it failed.
var batchFail = regexp.MustCompile(`BATCH-FAIL[^\r\n]*[\r\n]`)

// TestSmoke is the CI's smoke job, .github/ci/smoke.sh, for riscv64:
// each kernel boots on its own copy of the complete root, and cpurc
// runs glenda's smoke script, which compiles and runs the smoke test
// once the network is up.
func TestSmoke(t *testing.T) {
	t.Parallel()
	for _, kernel := range []string{rva23, rva23cpuwait} {
		t.Run(kernel, func(t *testing.T) {
			t.Parallel()
			smoke(t, kernel)
		})
	}
}

func smoke(t *testing.T, kernel string) {
	if *rootfs == "" {
		need(t, "no complete root: give -rootfs or set QTEST_ROOTFS")
	}
	usable(t, qemu.Machine{})
	dir := t.TempDir()
	if out, err := exec.Command("tar", "-xf", *rootfs, "-C", dir).CombinedOutput(); err != nil {
		t.Fatalf("tar -xf %s: %v: %s", *rootfs, err, strings.TrimSpace(string(out)))
	}
	if err := os.MkdirAll(filepath.Join(dir, "cfg/9"), 0755); err != nil {
		t.Fatal(err)
	}
	start := "/usr/glenda/bin/rc/smoke && echo BATCH-PASS || echo BATCH-FAIL\n"
	if err := os.WriteFile(filepath.Join(dir, "cfg/9/cpustart"), []byte(start), 0644); err != nil {
		t.Fatal(err)
	}
	vm := launch(t, qemu.Machine{
		Kernel: filepath.Join(dir, "riscv64", kernel),
		Mem:    "512M",
		Append: "console=0 user=glenda service=cpu nobootprompt=virtio9p nvram=/dev/sdF0/data",
		Args: []string{
			"-no-reboot",
			"-drive", "file=" + filepath.Join(dir, ".github/ci/cpu.nvram") + ",if=none,id=nvram,format=raw,readonly=on",
			"-device", "virtio-blk-pci,drive=nvram,disable-legacy=on",
			"-fsdev", "local,id=root,path=" + dir + ",security_model=none",
			"-device", "virtio-9p-pci,fsdev=root,mount_tag=root,disable-legacy=on",
			"-device", "virtio-net-pci,netdev=net0,mac=52:54:00:12:34:56,disable-legacy=on,romfile=",
			"-netdev", "user,id=net0",
		},
	})
	vm.Timeout = 15 * time.Minute
	vm.Fail = append(vm.Fail, batchFail)
	expect.NewC(t, vm.Session).Want("BATCH-PASS")
}
