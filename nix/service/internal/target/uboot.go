package target

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"nixy/internal/agent"
	"nixy/internal/board"
	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/kernelimg"
	"nixy/internal/power"
	"nixy/internal/serial"
	"nixy/internal/sshcmd"
	"nixy/internal/stage"
)

var uboot = Style{
	Name:   "uboot",
	Doc:    "a board that U-Boot starts: the kernel is staged over ssh, power cycled into U-Boot, and the serial console judged",
	Shared: true,
	Keys:   config.LabStanzaKeys,
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		lab, err := config.Lab(name, params)
		if err != nil {
			return nil, err
		}
		return &Target{BootArgs: true, Typed: true, Check: kernelimg.Validate, open: func(typed bool) (boot.Runner, func(), error) { return Board(lab, typed) }}, nil
	},
}

// findBoard is the lab's board, which the keys of the file describe: it
// is reached through the agent that has it if the file names one.
// The keys of set replace the file's.
func findBoard(cfg *config.Config, set map[string]json.RawMessage, log *slog.Logger) (*Target, error) {
	t := &Target{Name: config.Board, Style: uboot.Name, Check: kernelimg.Validate, Lock: BoardLock(cfg)}
	if cfg.Agent != "" {
		if len(set) > 0 {
			return nil, fmt.Errorf("the board is the agent %s's: set its keys in the agent's config", cfg.Agent)
		}
		t.Userland, t.Script = true, true
		t.open = func(bool) (boot.Runner, func(), error) { return Agent(cfg, log), nil, nil }
		return t, nil
	}
	if len(set) > 0 {
		var err error
		if cfg, err = cfg.Set(set); err != nil {
			return nil, err
		}
	}
	t.BootArgs, t.Typed = true, true
	t.open = func(typed bool) (boot.Runner, func(), error) { return Board(cfg, typed) }
	return t, nil
}

// Board is the board that cfg describes, with its serial port open:
// read-only, or for typing at too if typed.
func Board(cfg *config.Config, typed bool) (*board.Board, func(), error) {
	open := serial.Open
	if typed {
		open = serial.OpenConsole
	}
	port, err := open(cfg.Serial, cfg.Baud)
	if err != nil {
		return nil, nil, err
	}
	b := &board.Board{
		Config:  cfg.Board(),
		Power:   &power.Systemd{Unit: cfg.PowerUnit},
		Console: port,
		Stager:  BoardSSH(cfg),
	}
	if typed {
		b.Input = port
	}
	return b, func() { port.Close() }, nil
}

// BoardSSH is how the board's Linux is reached to stage a kernel.
func BoardSSH(cfg *config.Config) *stage.SSH {
	return &stage.SSH{
		Host:       cfg.BoardHost,
		Key:        cfg.SSHKey,
		KnownHosts: cfg.KnownHosts,
		Timeout:    2 * time.Minute,
		Retries:    6,
		RetryDelay: 10 * time.Second,
	}
}

// Agent is the agent that has the board, which jobs are asked of over
// ssh.
func Agent(cfg *config.Config, log *slog.Logger) *agent.Client {
	ssh := &sshcmd.Client{Host: cfg.Agent, Key: cfg.AgentKey, KnownHosts: cfg.AgentKnownHosts,
		Timeout: 2 * time.Minute, Retries: 5, RetryDelay: 15 * time.Second}
	if cfg.AgentProxy != "" {
		ssh.Options = []string{"ProxyCommand=" + cfg.AgentProxy}
	}
	return &agent.Client{Remote: ssh, Poll: 10 * time.Second, Timeout: cfg.AgentTimeout.D(),
		HealthWait: 15 * time.Minute, Log: log}
}
