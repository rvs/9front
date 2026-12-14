package target

import (
	"encoding/json"
	"log/slog"
	"time"

	"bvflab/internal/agent"
	"bvflab/internal/board"
	"bvflab/internal/boot"
	"bvflab/internal/config"
	"bvflab/internal/kernelimg"
	"bvflab/internal/power"
	"bvflab/internal/serial"
	"bvflab/internal/sshcmd"
	"bvflab/internal/stage"
)

var uboot = Style{
	Name:   "uboot",
	Doc:    "a board that U-Boot starts: the kernel is staged over ssh, power cycled into U-Boot, and the serial console judged",
	Shared: true,
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		lab, err := config.Lab(name, params)
		if err != nil {
			return nil, err
		}
		return &Target{BootArgs: true, Check: kernelimg.Validate, open: func() (boot.Runner, func(), error) { return Board(lab) }}, nil
	},
}

// findBoard is the lab's board, which the keys of the file describe: it
// is reached through the agent that has it if the file names one.
func findBoard(cfg *config.Config, log *slog.Logger) *Target {
	t := &Target{Name: config.Board, Style: uboot.Name, Check: kernelimg.Validate, Lock: BoardLock(cfg)}
	if cfg.Agent != "" {
		t.Userland, t.Script = true, true
		t.open = func() (boot.Runner, func(), error) { return Agent(cfg, log), nil, nil }
		return t
	}
	t.BootArgs = true
	t.open = func() (boot.Runner, func(), error) { return Board(cfg) }
	return t
}

// Board is the board that cfg describes, with its serial port open.
func Board(cfg *config.Config) (*board.Board, func(), error) {
	port, err := serial.Open(cfg.Serial, cfg.Baud)
	if err != nil {
		return nil, nil, err
	}
	b := &board.Board{
		Config:  cfg.Board(),
		Power:   &power.Systemd{Unit: cfg.PowerUnit},
		Console: port,
		Stager:  BoardSSH(cfg),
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
