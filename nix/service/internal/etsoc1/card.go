// Package etsoc1 boots 9front on the Maxion cores of an Esperanto
// ET-SoC-1 PCIe card and tests it on its console.
//
// The card sits in a host that runs et-maxion, which stops the Maxion
// cores, writes images into the card's DRAM through BAR0 and starts
// them.  Its UARTs come out of an FT4232H, on this machine or another
// one: the Maxion's console, which the tests type at, and the service
// processor's, which is only logged; one on another machine is read
// and typed at over ssh (serial.Dial).  A boot stages OpenSBI's fw_jump,
// the kernel, a device tree and a cleared configuration page on the
// host over ssh, checks them there, boots them, and drives the console
// while 9front runs from its RAM disk.  A program that needs no
// firmware, an ELF image, is booted by itself instead (Bare).
//
// A Target is the card as a boot.Machine, the style of boot of a card
// that a host loads: nixy boot judges the console by its markers, or
// runs the checks of a profile (ChecksFor) or the benchmarks (Bench) at
// it with boot.RunChecks.
package etsoc1

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"nixy/internal/boot"
	"nixy/internal/serial"
	"nixy/internal/sshcmd"
)

// Where et-maxion puts things in the card's DRAM.
const (
	FirmwareAddr  = 0x8004200000 // OpenSBI fw_jump, the entry
	KernelAddr    = 0x8600200000
	DTBAddr       = 0x860f000000
	ClearConfAddr = 0x8600010000
	ClearConfSize = 64 << 10 // zeros over the boot stub's configuration
)

// A Card is how to reach one.
type Card struct {
	Host    string // ssh destination of the card's host, e.g. root@card-host
	SSH     string // ssh program; ssh if empty
	Console string // the Maxion's UART, e.g. /dev/ttyUSB3, or HOST:PATH (serial.Dial)
	SP      string // the service processor's UART, logged if set
	Baud    int    // 115200 if zero
	// TypeDelay is the pause after each byte typed: the polled
	// console reads one byte at a time.
	TypeDelay time.Duration
	// Busy lists processes on the host that mean someone else is
	// using the card, as pgrep -f patterns; see DefaultBusy.
	Busy []string
	// Guard is a command for sh, run here, that must succeed before
	// the card is used.
	Guard string
	// Timeout bounds each wait for the console, and a boot's wait for
	// its verdict; 60 s if zero.
	Timeout time.Duration
	// Log, if not nil, gets the console's output too.
	Log io.Writer
	// Keep leaves the kernel running after the tests instead of stopping
	// the Maxion cores.
	Keep bool
}

// DefaultBusy are the SDK's and the lab's workloads: while one runs,
// the card's DRAM and cores are not ours.
var DefaultBusy = []string{"campaign", "et-kernel-run", "et-pvt-top", "et-sdk-test", "dev_mngt_service",
	"gtest", "burn", "st_launch", "it_test", "ut_test"}

// Images are what a boot of 9front loads.
type Images struct {
	Firmware []byte // OpenSBI fw_jump.bin linked at FirmwareAddr
	Kernel   []byte // 9maxion
	DTB      []byte
}

// A staging is what a boot puts on the card's host for et-maxion: the
// files, in the order that their sums are checked, and the arguments of
// et-maxion boot, which say where in the card they go and where they
// start.
type staging struct {
	names []string
	files map[string][]byte
	args  string
}

// staging is the files of a boot of 9front: OpenSBI, which starts, the
// kernel, the tree and a cleared configuration page.
func (im Images) staging() (staging, error) {
	if len(im.Firmware) == 0 || len(im.Kernel) == 0 || len(im.DTB) == 0 {
		return staging{}, fmt.Errorf("etsoc1: no firmware, kernel or device tree")
	}
	return staging{
		names: []string{"fw_jump.bin", "kernel", "maxion.dtb", "clear-conf.bin"},
		files: map[string][]byte{
			"fw_jump.bin":    im.Firmware,
			"kernel":         im.Kernel,
			"maxion.dtb":     im.DTB,
			"clear-conf.bin": make([]byte, ClearConfSize),
		},
		args: fmt.Sprintf("fw_jump.bin@%#x kernel@%#x maxion.dtb@%#x clear-conf.bin@%#x --dtb %#x --harts 0xf --settle 2000",
			FirmwareAddr, KernelAddr, DTBAddr, ClearConfAddr, DTBAddr),
	}, nil
}

func (c *Card) ssh(timeout time.Duration) *sshcmd.Client {
	return &sshcmd.Client{
		Host:    c.Host,
		Command: c.SSH,
		Timeout: timeout,
	}
}

// pattern is a pgrep -f pattern that matches the names but not
// itself, in the shell that runs it: [c]ampaign.
func pattern(names []string) string {
	var p []string
	for _, n := range names {
		p = append(p, "["+n[:1]+"]"+n[1:])
	}
	return strings.Join(p, "|")
}

// Free fails if the guard does, or the host runs a workload in Busy.
func (c *Card) Free(ctx context.Context) error {
	if c.Guard != "" {
		if b, err := exec.CommandContext(ctx, "sh", "-c", c.Guard).CombinedOutput(); err != nil {
			return fmt.Errorf("etsoc1: guard: %v: %s", err, strings.TrimSpace(string(b)))
		}
	}
	busy := c.Busy
	if busy == nil {
		busy = DefaultBusy
	}
	out, err := c.ssh(30*time.Second).Run(ctx, nil, "pgrep -af '"+pattern(busy)+"' || true")
	if err != nil {
		return err
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		return fmt.Errorf("etsoc1: the card is busy: %s", firstLine(s))
	}
	return nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// bootScript stages the files from the tar on its input in a fresh
// directory, checks them and boots them; the directory goes in the end.
func bootScript(st staging) string {
	var sums strings.Builder
	for _, n := range st.names {
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(st.files[n]), n)
	}
	return fmt.Sprintf(`set -e
d=$(mktemp -d /tmp/nixy-maxion.XXXXXX)
trap 'rm -rf "$d"' EXIT
tar -xf - -C "$d"
cd "$d"
sha256sum -c --quiet <<'EOF'
%sEOF
et-maxion boot %s
`, sums.String(), st.args)
}

func archive(st staging) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, n := range st.names {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(st.files[n])), ModTime: time.Unix(0, 0)})
		tw.Write(st.files[n])
	}
	tw.Close()
	return b.Bytes()
}

// boot stages and starts the files; et-maxion's report goes to log.
func (c *Card) boot(ctx context.Context, st staging, log io.Writer) error {
	// et-maxion stops, writes and starts in one go, so it is safe to
	// run again if ssh could not connect.
	cl := c.ssh(2 * time.Minute)
	cl.Retries, cl.RetryDelay = 2, 5*time.Second
	out, err := cl.RunRetry(ctx, archive(st), bootScript(st))
	log.Write(out)
	if err != nil {
		fmt.Fprintf(log, "%v\n", err)
		return fmt.Errorf("etsoc1: boot: %w", err)
	}
	return checkStarted(string(out))
}

// checkStarted reads et-maxion's report: the cores must have started
// and no hart may have trapped in the boot stub.  The stub prints and
// parks a hart that does, and the next stage has not yet set its own
// trap vector by then, so what it was given to run is not code.
func checkStarted(out string) error {
	if !strings.Contains(out, "started entry=") {
		return fmt.Errorf("etsoc1: et-maxion did not start the cores: %s", lastLine(out))
	}
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "status=") && !strings.HasPrefix(l, "status=0 "):
			return fmt.Errorf("etsoc1: et-maxion: %s", strings.TrimSpace(l))
		case strings.HasPrefix(l, "TRAP:"):
			return fmt.Errorf("etsoc1: a hart trapped in the boot stub: %s", strings.TrimSpace(strings.TrimPrefix(l, "TRAP:")))
		}
	}
	return nil
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// Stop puts the Maxion cores back into reset.
func (c *Card) Stop(ctx context.Context) error {
	_, err := c.ssh(time.Minute).Run(ctx, nil, "et-maxion stop")
	return err
}

// slowWriter types one byte at a time.
type slowWriter struct {
	w     io.Writer
	delay time.Duration
}

func (s slowWriter) Write(b []byte) (int, error) {
	for i := range b {
		if _, err := s.w.Write(b[i : i+1]); err != nil {
			return i, err
		}
		time.Sleep(s.delay)
	}
	return len(b), nil
}

// Run boots the images and runs checks on the console, as
// boot.RunChecks does.  out gets the logs of the boot, console.log
// among them, and so does the card's Log.
func (c *Card) Run(ctx context.Context, im Images, checks []boot.Check, out string, report func(boot.Result)) ([]boot.Result, error) {
	t := &Target{Card: *c, Firmware: im.Firmware, DTB: im.DTB, Out: out}
	return boot.RunChecks(ctx, t, boot.Job{Kernel: im.Kernel}, checks, c.Log, report)
}

// logPort copies a read-only UART to a file until stop.
func logPort(path string, baud int, ssh, file string) (stop func(), err error) {
	p, err := serial.Dial(path, baud, false, ssh)
	if err != nil {
		return nil, err
	}
	f, err := os.Create(file)
	if err != nil {
		p.Close()
		return nil, err
	}
	p.Discard()
	done := make(chan struct{})
	go func() {
		defer close(done)
		io.Copy(f, p)
	}()
	return func() {
		p.Close()
		<-done
		f.Close()
	}, nil
}
