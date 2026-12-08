package etsoc1

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"os/exec"
	"strings"
	"text/template"
)

//go:embed maxion.dts.tmpl
var dtsText string

var dtsTmpl = template.Must(template.New("maxion.dts").Parse(dtsText))

// A Layout is what the device tree gives 9front.
type Layout struct {
	// All gives it all 32 GiB of the card's DRAM but the firmware's
	// 128 MiB; otherwise it gets the GiB at 0x8600000000 it loads in.
	All bool
	// Harts is how many of the four harts 9front starts, *ncpu.
	Harts int
	// BootArgs replaces the boot arguments the layout implies.
	BootArgs string
}

// Mem is how much RAM the layout gives.
func (l Layout) Mem() int64 {
	if l.All {
		return 32<<30 - 128<<20
	}
	return 1 << 30
}

// Args is the kernel command line.
func (l Layout) Args() string {
	if l.BootArgs != "" {
		return l.BootArgs
	}
	a := fmt.Sprintf("console=0 user=glenda *ncpu=%d *uartpoll=1", l.harts())
	if l.All {
		// The page tables and Proc structures for 32 GiB fit in 3%;
		// the default 30% would keep 9 GiB from user space.
		a += " *kernelpercent=3"
	}
	return a
}

func (l Layout) harts() int {
	if l.Harts == 0 {
		return 1
	}
	return l.Harts
}

func (l Layout) check() error {
	if l.Harts < 0 || l.Harts > 4 {
		return fmt.Errorf("etsoc1: %d harts; the Maxion has four", l.Harts)
	}
	if strings.ContainsAny(l.BootArgs, "\"\\\n") {
		return fmt.Errorf("etsoc1: boot arguments with quotes, backslashes or newlines")
	}
	return nil
}

// DTS is the device tree source for the layout.
func (l Layout) DTS() (string, error) {
	if err := l.check(); err != nil {
		return "", err
	}
	var b strings.Builder
	err := dtsTmpl.Execute(&b, struct {
		All      bool
		BootArgs string
	}{l.All, l.Args()})
	return b.String(), err
}

// DTB compiles the layout's tree with dtc.
func (l Layout) DTB(ctx context.Context) ([]byte, error) {
	src, err := l.DTS()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, DTC, "-q", "-I", "dts", "-O", "dtb", "-")
	cmd.Stdin = strings.NewReader(src)
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("dtc: %v: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	return b, nil
}

// DTC is the device tree compiler.
var DTC = "dtc"
