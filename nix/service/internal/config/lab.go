package config

import (
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"time"

	"nixy/internal/board"
)

// A Lab is a board that U-Boot starts, which a stanza of style uboot
// describes: where it is, how it is powered and reached, and what it is
// given.
type Lab struct {
	Serial       string   `json:"serial" doc:"the board's serial console, a tty here or HOST:PATH on HOST over ssh; required"`
	Baud         int      `json:"baud" doc:"the serial console's rate"`
	BoardHost    string   `json:"board_host" doc:"ssh destination of the board's staging account, in its Linux; required"`
	SSHKey       string   `json:"ssh_key" doc:"ssh key file for board_host"`
	KnownHosts   string   `json:"known_hosts" doc:"known_hosts file for board_host"`
	BoardDir     string   `json:"board_dir" doc:"the staging directory as U-Boot names it"`
	DTB          string   `json:"dtb" doc:"device tree file in board_dir, provisioned once"`
	PowerUnit    string   `json:"power_unit" doc:"systemd unit that powers the board, with %s for on or off; required"`
	BootArgs     string   `json:"boot_args" doc:"the kernel's command line"`
	LoadCmd      string   `json:"load_cmd" doc:"U-Boot's load command up to the address"`
	KernelAddr   string   `json:"kernel_addr" doc:"where U-Boot loads the kernel"`
	FDTAddr      string   `json:"fdt_addr" doc:"where U-Boot loads the device tree"`
	OffTime      Duration `json:"off_time" doc:"how long the board is off before power on"`
	JobTimeout   Duration `json:"job_timeout" doc:"start to verdict"`
	Linger       Duration `json:"linger" doc:"how long the console is read after the verdict"`
	LinuxTimeout Duration `json:"linux_timeout" doc:"power on to the linux_ready line"`
	RecoverTries int      `json:"recover_tries" doc:"power cycles to bring Linux back"`
	LinuxReady   string   `json:"linux_ready" doc:"pattern of the console line that says Linux is up"`
	Pass         []string `json:"pass" doc:"patterns of a console line that passes the kernel"`
	Fail         []string `json:"fail" doc:"patterns of a console line that fails the kernel"`
	RootAddr     string   `json:"root_addr" doc:"the host's IPv4 address on the board's network, where nixy 9p serves the root of the agent's userland jobs; the agent runs none without it"`
	UserlandArgs string   `json:"userland_boot_args" doc:"the kernel's command line in the agent's userland jobs, which mounts the root; one of root_addr if not given"`

	pass, fail []*regexp.Regexp
	ready      *regexp.Regexp
}

func labDefaults() Lab {
	return Lab{
		Baud:         115200,
		SSHKey:       "/etc/nixy/board_ed25519",
		KnownHosts:   "/etc/nixy/board_known_hosts",
		BoardDir:     "bvf/",
		DTB:          "board.dtb",
		BootArgs:     "console=0",
		LoadCmd:      "load mmc 0:${distro_bootpart}",
		KernelAddr:   "0x80200000",
		FDTAddr:      "0x8a000000",
		OffTime:      Duration(5 * time.Second),
		JobTimeout:   Duration(2 * time.Minute),
		Linger:       Duration(10 * time.Second),
		LinuxTimeout: Duration(3 * time.Minute),
		RecoverTries: 3,
		LinuxReady:   "login:",
		Pass:         []string{"bootargs is"},
		Fail:         []string{"panic: "},
	}
}

// ParseLab reads the board of the stanza of the target called name: the
// defaults with the stanza's keys over them.
func ParseLab(name string, params map[string]json.RawMessage) (*Lab, error) {
	what := "config: targets." + name
	c := labDefaults()
	if err := Decode(what, params, &c); err != nil {
		return nil, err
	}
	for k, v := range map[string]string{"serial": c.Serial, "board_host": c.BoardHost, "power_unit": c.PowerUnit} {
		if v == "" {
			return nil, fmt.Errorf("%s: %s is required", what, k)
		}
	}
	var err error
	if c.pass, err = compile("pass", c.Pass); err != nil {
		return nil, fmt.Errorf("%s: %v", what, err)
	}
	if c.fail, err = compile("fail", c.Fail); err != nil {
		return nil, fmt.Errorf("%s: %v", what, err)
	}
	if c.ready, err = regexp.Compile(c.LinuxReady); err != nil || c.LinuxReady == "" {
		return nil, fmt.Errorf("%s: linux_ready %q: %v", what, c.LinuxReady, err)
	}
	if !reUnit.MatchString(c.PowerUnit) {
		return nil, fmt.Errorf("%s: power_unit %q must be a .service name with one %%s", what, c.PowerUnit)
	}
	if !reHost.MatchString(c.BoardHost) {
		return nil, fmt.Errorf("%s: board_host %q is not user@host", what, c.BoardHost)
	}
	if _, err := board.JobScript(c.Board(), "check"); err != nil {
		return nil, fmt.Errorf("%s: boot_args, load_cmd, kernel_addr, fdt_addr, board_dir or dtb: %w", what, err)
	}
	if c.RootAddr != "" {
		if ip := net.ParseIP(c.RootAddr); ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("%s: root_addr %q is not an IPv4 address", what, c.RootAddr)
		}
		if c.UserlandArgs == "" {
			c.UserlandArgs = UserlandArgs(c.RootAddr)
		}
	}
	if c.UserlandArgs != "" {
		ub := c.Board()
		ub.BootArgs = c.UserlandArgs
		if _, err := board.JobScript(ub, "check"); err != nil {
			return nil, fmt.Errorf("%s: userland_boot_args: %w", what, err)
		}
	}
	return &c, nil
}

// UserlandArgs is the command line that boots a kernel on the root
// that addr serves, as the board's user.
func UserlandArgs(addr string) string {
	return "console=0 nobootprompt=tcp fs=" + addr + " auth=" + addr + " user=glenda service=terminal"
}

// LabKeys are the keys of a board that a stanza describes, with their
// values in it, or the defaults.
func LabKeys(what string, params map[string]json.RawMessage) ([]Key, error) {
	c := labDefaults()
	err := Decode(what, params, &c)
	return Keys(&c, nil), err
}

// Board returns the board's configuration.
func (c *Lab) Board() board.Config {
	return board.Config{
		OffTime:      c.OffTime.D(),
		JobTimeout:   c.JobTimeout.D(),
		Linger:       c.Linger.D(),
		LinuxTimeout: c.LinuxTimeout.D(),
		LinuxReady:   c.ready,
		Pass:         c.pass,
		Fail:         c.fail,
		BootArgs:     c.BootArgs,
		LoadCmd:      c.LoadCmd,
		KernelAddr:   c.KernelAddr,
		FDTAddr:      c.FDTAddr,
		Dir:          c.BoardDir,
		DTB:          c.DTB,
		RecoverTries: c.RecoverTries,
	}
}
