// Package power switches the board's power.
//
// The service never holds the keys of the power switch.  It asks systemd
// to start a root-owned oneshot unit, the board's power_unit with on or
// off, which polkit lets the service user start and nothing else.
package power

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

type Systemd struct {
	Unit      string // instance unit name pattern, e.g. "bvf-power@%s.service"
	Systemctl string // default "systemctl"
	// Run executes a command; nil means os/exec.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func (s *Systemd) On(ctx context.Context) error  { return s.start(ctx, "on") }
func (s *Systemd) Off(ctx context.Context) error { return s.start(ctx, "off") }

func (s *Systemd) start(ctx context.Context, state string) error {
	run := s.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	name := s.Systemctl
	if name == "" {
		name = "systemctl"
	}
	// start blocks until a oneshot unit finishes and fails if it fails.
	out, err := run(ctx, name, "--no-ask-password", "start", fmt.Sprintf(s.Unit, state))
	if err != nil {
		return fmt.Errorf("power %s: %v: %s", state, err, strings.TrimSpace(string(out)))
	}
	return nil
}
