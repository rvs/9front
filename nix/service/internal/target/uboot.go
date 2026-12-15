package target

import (
	"encoding/json"
	"fmt"
	"time"

	"nixy/internal/board"
	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/kernelimg"
	"nixy/internal/power"
	"nixy/internal/serial"
	"nixy/internal/stage"
)

var uboot = Style{
	Name:   "uboot",
	Doc:    "a board that U-Boot starts: the kernel is staged over ssh, power cycled into U-Boot, and the serial console judged",
	Shared: true,
	Keys:   config.LabKeys,
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		lab, err := config.ParseLab(name, params)
		if err != nil {
			return nil, err
		}
		return &Target{BootArgs: true, Typed: true, Check: kernelimg.Validate, lab: lab,
			open: func(typed bool) (boot.Runner, func(), error) { return Board(lab, typed) }}, nil
	},
}

// Lab is the board of the target called name, which must be of style
// uboot, and the lock of the target.
func Lab(cfg *config.Config, name string) (*config.Lab, string, error) {
	t, err := Find(cfg, name, nil, nil)
	if err != nil {
		return nil, "", err
	}
	if t.lab == nil {
		return nil, "", fmt.Errorf("target %s is of style %s, not a board of this host's (%s)", name, t.Style, uboot.Name)
	}
	return t.lab, t.Lock, nil
}

// Board is the board that lab describes, with its serial port open:
// read-only, or for typing at too if typed.
func Board(lab *config.Lab, typed bool) (*board.Board, func(), error) {
	open := serial.Open
	if typed {
		open = serial.OpenConsole
	}
	port, err := open(lab.Serial, lab.Baud)
	if err != nil {
		return nil, nil, err
	}
	b := &board.Board{
		Config:  lab.Board(),
		Power:   &power.Systemd{Unit: lab.PowerUnit},
		Console: port,
		Stager:  BoardSSH(lab),
	}
	if typed {
		b.Input = port
	}
	return b, func() { port.Close() }, nil
}

// BoardSSH is how the board's Linux is reached to stage a kernel.
func BoardSSH(lab *config.Lab) *stage.SSH {
	return &stage.SSH{
		Host:       lab.BoardHost,
		Key:        lab.SSHKey,
		KnownHosts: lab.KnownHosts,
		Timeout:    2 * time.Minute,
		Retries:    6,
		RetryDelay: 10 * time.Second,
	}
}
