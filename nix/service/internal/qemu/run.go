package qemu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ProbeTimeout bounds an accelerator probe.
var ProbeTimeout = 10 * time.Second

// KittyRestore undoes the modes a Kitty guest may have set in the
// terminal.
const KittyRestore = "\033[<u\033[?2048l\033[?2004l\033[?1004l\033[?1016l\033[?1006l\033[?1003l\033[?7h\033[?25h\033[?1049l"

// QMPProbe initializes a paused machine and quits it over QMP: compiled
// support and device permissions alone do not prove an accelerator
// works.  A probe that does not finish in ProbeTimeout fails.
func QMPProbe(qemu string, args []string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), ProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, qemu, args...)
	cmd.Stdin = strings.NewReader("{\"execute\":\"qmp_capabilities\"}\n{\"execute\":\"quit\"}\n")
	cmd.WaitDelay = time.Second
	return cmd.Run() == nil
}

// Prepare writes the files that p's command line names.
func (p *Plan) Prepare() error {
	for path, b := range p.Files {
		if err := write(path, b); err != nil {
			return err
		}
	}
	if p.ELF != nil {
		k, err := os.ReadFile(p.ELF.Kernel)
		if err != nil {
			return fmt.Errorf("qemu: %w", err)
		}
		return write(p.ELF.Path, WrapELF(k, p.ELF.Addr))
	}
	return nil
}

func write(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("qemu: %w", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return fmt.Errorf("qemu: %w", err)
	}
	return nil
}

// Command returns QEMU's command, killed when ctx is done.
func (p *Plan) Command(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, p.Qemu, p.Args...)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}
