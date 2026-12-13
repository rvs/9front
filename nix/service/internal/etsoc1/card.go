// Package etsoc1 boots 9front on the Maxion cores of an Esperanto
// ET-SoC-1 PCIe card and tests it on its console.
//
// The card sits in a host that runs et-maxion, which stops the Maxion
// cores, writes images into the card's DRAM through BAR0 and starts
// them.  Its UARTs come out of an FT4232H, on this machine or another
// one: the Maxion's console, which the tests type at, and the service
// processor's, which is only logged.  A boot stages OpenSBI's fw_jump,
// the kernel, a device tree and a cleared configuration page on the
// host over ssh, checks them there, boots them, and drives the console
// while 9front runs from its RAM disk.
package etsoc1

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bvflab/internal/expect"
	"bvflab/internal/serial"
	"bvflab/internal/sshcmd"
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
	Host    string // ssh destination of the card's host, e.g. root@esperanto-soc5
	SSH     string // ssh program; ssh if empty
	Console string // the Maxion's UART, e.g. /dev/ttyUSB3
	SP      string // the service processor's UART, logged if set
	Baud    int    // 115200 if zero
	// TypeDelay is the pause after each byte typed: the polled
	// console reads one byte at a time.
	TypeDelay time.Duration
	// Busy lists processes on the host that mean someone else is
	// using the card, as pgrep -f patterns; see DefaultBusy.
	Busy []string
	// Timeout bounds each wait for the console; 60 s if zero.
	Timeout time.Duration
	// Log, if not nil, gets the console's output too.
	Log io.Writer
	// Keep leaves 9front running after the tests instead of stopping
	// the Maxion cores.
	Keep bool
}

// DefaultBusy are the SDK's and the lab's workloads: while one runs,
// the card's DRAM and cores are not ours.
var DefaultBusy = []string{"campaign", "et-kernel-run", "et-pvt-top", "et-sdk-test", "dev_mngt_service",
	"gtest", "burn", "st_launch", "it_test", "ut_test"}

// Images are what a boot loads.
type Images struct {
	Firmware []byte // OpenSBI fw_jump.bin linked at FirmwareAddr
	Kernel   []byte // 9maxion
	DTB      []byte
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

// Free fails if the host runs a workload in Busy.
func (c *Card) Free(ctx context.Context) error {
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

// bootScript stages the images from the tar on its input in a fresh
// directory, checks them and boots them; the directory goes in the end.
func bootScript(im Images, files map[string][]byte) string {
	var sums strings.Builder
	for _, n := range []string{"fw_jump.bin", "kernel", "maxion.dtb", "clear-conf.bin"} {
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(files[n]), n)
	}
	return fmt.Sprintf(`set -e
d=$(mktemp -d /tmp/bvf-lab-maxion.XXXXXX)
trap 'rm -rf "$d"' EXIT
tar -xf - -C "$d"
cd "$d"
sha256sum -c --quiet <<'EOF'
%sEOF
et-maxion boot fw_jump.bin@%#x kernel@%#x maxion.dtb@%#x clear-conf.bin@%#x --dtb %#x --harts 0xf --settle 2000
`, sums.String(), FirmwareAddr, KernelAddr, DTBAddr, ClearConfAddr, DTBAddr)
}

func archive(files map[string][]byte) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, n := range []string{"fw_jump.bin", "kernel", "maxion.dtb", "clear-conf.bin"} {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(files[n])), ModTime: time.Unix(0, 0)})
		tw.Write(files[n])
	}
	tw.Close()
	return b.Bytes()
}

// boot stages and starts the images; et-maxion's report goes to log.
func (c *Card) boot(ctx context.Context, im Images, log io.Writer) error {
	if len(im.Firmware) == 0 || len(im.Kernel) == 0 || len(im.DTB) == 0 {
		return fmt.Errorf("etsoc1: no firmware, kernel or device tree")
	}
	files := map[string][]byte{
		"fw_jump.bin":    im.Firmware,
		"kernel":         im.Kernel,
		"maxion.dtb":     im.DTB,
		"clear-conf.bin": make([]byte, ClearConfSize),
	}
	// et-maxion stops, writes and starts in one go, so it is safe to
	// run again if ssh could not connect.
	cl := c.ssh(2 * time.Minute)
	cl.Retries, cl.RetryDelay = 2, 5*time.Second
	out, err := cl.RunRetry(ctx, archive(files), bootScript(im, files))
	log.Write(out)
	if err != nil {
		fmt.Fprintf(log, "%v\n", err)
		return fmt.Errorf("etsoc1: boot: %w", err)
	}
	return checkStarted(string(out))
}

// checkStarted reads et-maxion's report: the cores must have started
// and the boot stub must have jumped on every hart.
func checkStarted(out string) error {
	if !strings.Contains(out, "started entry=") {
		return fmt.Errorf("etsoc1: et-maxion did not start the cores: %s", lastLine(out))
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "status=") && !strings.HasPrefix(l, "status=0 ") {
			return fmt.Errorf("etsoc1: et-maxion: %s", strings.TrimSpace(l))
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

// Result is how a check went; Err is nil if it passed, ErrNotRun if
// an earlier one failed.
type Result struct {
	Name string
	Err  error
}

// ErrNotRun is the result of the checks after a failure.
var ErrNotRun = fmt.Errorf("not run")

// Run boots the images and runs checks on the console, in order, up to
// the first failure.  The first check gets the boot: it should wait for
// the prompt and start the shell.  out gets console.log, sp.log if
// the card has an SP console, and et-maxion.log.  Run's error is about
// the card, not the checks: a boot that never started.
func (c *Card) Run(ctx context.Context, im Images, checks []Check, out string, report func(Result)) ([]Result, error) {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	if err := c.Free(ctx); err != nil {
		return nil, err
	}
	baud := c.Baud
	if baud == 0 {
		baud = 115200
	}
	con, err := serial.OpenConsole(c.Console, baud)
	if err != nil {
		return nil, err
	}
	defer con.Close()
	if c.SP != "" {
		stop, err := logPort(c.SP, baud, filepath.Join(out, "sp.log"))
		if err != nil {
			return nil, err
		}
		defer stop()
	}
	clog, err := os.Create(filepath.Join(out, "console.log"))
	if err != nil {
		return nil, err
	}
	defer clog.Close()
	elog, err := os.Create(filepath.Join(out, "et-maxion.log"))
	if err != nil {
		return nil, err
	}
	defer elog.Close()

	con.Discard()
	s := expect.New(con, slowWriter{con, c.TypeDelay})
	defer s.Close()
	s.Log = clog
	if c.Log != nil {
		s.Log = io.MultiWriter(clog, c.Log)
	}
	s.Timeout = c.Timeout
	if s.Timeout == 0 {
		s.Timeout = 60 * time.Second
	}
	// The console must be read while et-maxion writes the images:
	// OpenSBI prints as soon as it starts.
	booted := make(chan error, 1)
	go func() {
		err := c.boot(ctx, im, elog)
		if err != nil {
			con.Close() // ends the first check's wait
		}
		booted <- err
	}()

	var results []Result
	failed := false
	for i, ch := range checks {
		r := Result{Name: ch.Name, Err: ErrNotRun}
		if !failed {
			r.Err = expect.Script(s, ch.Script)
			fmt.Fprintf(clog, "\n[etsoc1: %s: %s]\n", ch.Name, verdict(r.Err))
			failed = r.Err != nil
		}
		if i == 0 {
			// A failed boot fails the card, not the check.
			if err := <-booted; err != nil {
				return nil, err
			}
		}
		results = append(results, r)
		if report != nil {
			report(r)
		}
	}
	if len(checks) == 0 {
		if err := <-booted; err != nil {
			return nil, err
		}
	}
	if !c.Keep {
		if err := c.Stop(context.WithoutCancel(ctx)); err != nil {
			return results, fmt.Errorf("etsoc1: stopping the Maxion: %w", err)
		}
	}
	return results, nil
}

func verdict(err error) string {
	if err == nil {
		return "PASS"
	}
	return "FAIL: " + err.Error()
}

// logPort copies a read-only UART to a file until stop.
func logPort(path string, baud int, file string) (stop func(), err error) {
	p, err := serial.Open(path, baud)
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
