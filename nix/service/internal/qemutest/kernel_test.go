package qemutest

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var kernel = flag.String("kernel", "", "riscv64 kernel to run the tests on in QEMU, e.g. riscv64/9rva23")

// TestKernel runs the tests on a real kernel when -kernel names one:
//
//	go test ./internal/qemutest -kernel /path/to/9rva23 -run 'Kernel/(virt|smp)$' -v
//
// The tests are the ones for the kernel's name, as Select picks them.  Console logs go to the test's artifact directory
// with -artifacts, a temporary one without.
func TestKernel(t *testing.T) {
	if *kernel == "" {
		t.Skip("no -kernel")
	}
	k, err := filepath.Abs(*kernel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(k); err != nil {
		t.Fatal(err)
	}
	tests, _ := Select(k, nil)
	for _, x := range tests {
		t.Run(x.Name, func(t *testing.T) {
			t.Parallel()
			out := t.ArtifactDir()
			r := Run(context.Background(), x, k, out)
			if r.Err != nil {
				log, _ := os.ReadFile(filepath.Join(out, x.Name+".log"))
				t.Logf("console:\n%s", tail(string(log), 40))
				t.Fatal(r.Err)
			}
		})
	}
}

func tail(s string, n int) string {
	l := strings.Split(s, "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}
