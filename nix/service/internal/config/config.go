// Package config reads the service's JSON configuration.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"nixy/internal/board"
)

// Duration is a time.Duration written as a Go duration string.
type Duration time.Duration

func (d Duration) D() time.Duration { return time.Duration(d) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("want a duration string like \"90s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

type Config struct {
	// GitHub
	Repo           string   `json:"repo"`    // owner/name
	APIURL         string   `json:"api_url"` // REST API root
	Workflow       string   `json:"workflow"`
	AppID          string   `json:"app_id"` // app ID or client ID, the JWT issuer
	InstallationID int64    `json:"installation_id"`
	PrivateKey     string   `json:"private_key"` // path
	CheckName      string   `json:"check_name"`
	ArtifactPrefix string   `json:"artifact_prefix"`
	Tarball        string   `json:"tarball"` // inside the artifact zip
	Kernel         string   `json:"kernel"`  // inside the tarball
	AllowForks     bool     `json:"allow_forks"`
	MaxAge         Duration `json:"max_age"` // ignore runs older than this
	PollInterval   Duration `json:"poll_interval"`
	RetestCommand  string   `json:"retest_command"`
	Trusted        []string `json:"trusted"` // author associations allowed to retest
	CommentOnPR    bool     `json:"comment_on_pr"`
	Userland       bool     `json:"userland"` // also boot on the run's userland and run its tests

	// controller to agent; without agent the board is local
	Agent           string   `json:"agent"`             // ssh destination of the agent's account
	AgentKey        string   `json:"agent_key"`         // path
	AgentKnownHosts string   `json:"agent_known_hosts"` // path
	AgentProxy      string   `json:"agent_proxy"`       // ssh ProxyCommand, if any
	AgentTimeout    Duration `json:"agent_timeout"`     // from submission to report

	// lab
	SpoolDir         string   `json:"spool_dir"` // the agent's
	StateDir         string   `json:"state_dir"`
	Serial           string   `json:"serial" doc:"the board's serial console, a tty; required in a stanza"`
	Baud             int      `json:"baud" doc:"the serial console's rate"`
	BoardHost        string   `json:"board_host" doc:"ssh destination of the board's staging account, in its Linux; required in a stanza"`
	SSHKey           string   `json:"ssh_key" doc:"ssh key file for board_host"`
	KnownHosts       string   `json:"known_hosts" doc:"known_hosts file for board_host"`
	BoardDir         string   `json:"board_dir" doc:"the staging directory as U-Boot names it"`
	DTB              string   `json:"dtb" doc:"device tree file in board_dir, provisioned once"`
	PowerUnit        string   `json:"power_unit" doc:"systemd unit that powers the board, with %s for on or off; required in a stanza"`
	BootArgs         string   `json:"boot_args" doc:"the kernel's command line"`
	LoadCmd          string   `json:"load_cmd" doc:"U-Boot's load command up to the address"`
	KernelAddr       string   `json:"kernel_addr" doc:"where U-Boot loads the kernel"`
	FDTAddr          string   `json:"fdt_addr" doc:"where U-Boot loads the device tree"`
	OffTime          Duration `json:"off_time" doc:"how long the board is off before power on"`
	JobTimeout       Duration `json:"job_timeout" doc:"start to verdict"`
	Linger           Duration `json:"linger" doc:"how long the console is read after the verdict"`
	LinuxTimeout     Duration `json:"linux_timeout" doc:"power on to the linux_ready line"`
	RecoverTries     int      `json:"recover_tries" doc:"power cycles to bring Linux back"`
	LinuxReady       string   `json:"linux_ready" doc:"pattern of the console line that says Linux is up"`
	Pass             []string `json:"pass" doc:"patterns of a console line that passes the kernel"`
	Fail             []string `json:"fail" doc:"patterns of a console line that fails the kernel"`
	UserlandDir      string   `json:"userland_dir"`       // roots and the served root link
	UserlandBootArgs string   `json:"userland_boot_args"` // mount the served root
	UserlandTest     string   `json:"userland_test"`      // rc command the booted system runs
	UserlandTimeout  Duration `json:"userland_timeout"`
	UserlandFail     []string `json:"userland_fail"` // besides the tests' own failure

	// Targets are the machines that nixy boot can boot besides the
	// lab's board, which is this file's own keys: each is an object
	// whose style says how the machine boots and whose other keys are
	// that style's.  See package target.
	Targets map[string]json.RawMessage `json:"targets"`

	pass, fail, userlandFail []*regexp.Regexp
	ready                    *regexp.Regexp
	stanzas                  map[string]Stanza
}

func defaults() Config {
	return Config{
		APIURL:         "https://api.github.com",
		Workflow:       "kernel.yml",
		PrivateKey:     "/etc/nixy/app.pem",
		CheckName:      "BeagleV-Fire",
		ArtifactPrefix: "root-riscv64-",
		Tarball:        "root-riscv64.tar.gz",
		AllowForks:     true,
		MaxAge:         Duration(72 * time.Hour),
		PollInterval:   Duration(time.Minute),
		RetestCommand:  "/nixy retest",
		Trusted:        []string{"OWNER", "MEMBER", "COLLABORATOR"},

		AgentKey:        "/etc/nixy/agent_ed25519",
		AgentKnownHosts: "/etc/nixy/agent_known_hosts",
		AgentTimeout:    Duration(20 * time.Minute),

		SpoolDir:     "/var/lib/nixy/spool",
		StateDir:     "/var/lib/nixy",
		Serial:       "/dev/serial/by-id/usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0",
		Baud:         115200,
		BoardHost:    "nixy@10.45.0.60",
		SSHKey:       "/etc/nixy/board_ed25519",
		KnownHosts:   "/etc/nixy/board_known_hosts",
		BoardDir:     "bvf/",
		DTB:          "board.dtb",
		PowerUnit:    "bvf-power@%s.service",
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

		UserlandDir:      "/var/lib/nixy/userland",
		UserlandBootArgs: "console=0 nobootprompt=tcp fs=10.45.0.1 auth=10.45.0.1 user=glenda service=terminal",
		UserlandTest:     "/usr/glenda/bin/rc/smoke",
		UserlandTimeout:  Duration(5 * time.Minute),
		UserlandFail:     []string{"panic: ", "bootargs is", "address is", `user\[`},
	}
}

var reHost = regexp.MustCompile(`^[a-z_][a-z0-9_-]*@[A-Za-z0-9.-]+$`)

var reUnit = regexp.MustCompile(`^[A-Za-z0-9@_.-]*%s[A-Za-z0-9@_.-]*\.service$`)

// Parse reads the configuration of the GitHub service.
func Parse(b []byte) (*Config, error) {
	c, err := parse(b)
	if err != nil {
		return nil, err
	}
	switch {
	case strings.Count(c.Repo, "/") != 1 || strings.HasPrefix(c.Repo, "/") || strings.HasSuffix(c.Repo, "/"):
		return nil, fmt.Errorf("config: repo %q is not owner/name", c.Repo)
	case !strings.HasPrefix(c.APIURL, "https://") && !strings.HasPrefix(c.APIURL, "http://127.0.0.1:"):
		return nil, fmt.Errorf("config: api_url %q is not https", c.APIURL)
	case c.AppID == "":
		return nil, fmt.Errorf("config: app_id is required")
	case c.Kernel == "":
		return nil, fmt.Errorf("config: kernel is required")
	case c.PollInterval.D() < 10*time.Second:
		return nil, fmt.Errorf("config: poll_interval %v is too short", c.PollInterval.D())
	case c.MaxAge.D() <= 0:
		return nil, fmt.Errorf("config: max_age must be positive")
	case c.Userland && c.Agent == "":
		return nil, fmt.Errorf("config: userland needs an agent: a board on this host boots the kernel alone, with no root")
	}
	return c, nil
}

// ParseLocal reads the configuration needed to boot a local kernel.
func ParseLocal(b []byte) (*Config, error) { return parse(b) }

func parse(b []byte) (*Config, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return parseKeys(raw)
}

// Decode reads the keys of an object into v, which has no field for
// any other.  Errors name the key, after what.
func Decode(what string, keys map[string]json.RawMessage, v any) error {
	// One key at a time, so that errors name the key.
	for k, val := range keys {
		one, _ := json.Marshal(map[string]json.RawMessage{k: val})
		dec := json.NewDecoder(bytes.NewReader(one))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			return fmt.Errorf("%s: %s: %w", what, k, err)
		}
	}
	return nil
}

func parseKeys(raw map[string]json.RawMessage) (*Config, error) {
	c := defaults()
	if err := Decode("config", raw, &c); err != nil {
		return nil, err
	}
	var err error
	if c.stanzas, err = stanzas(c.Targets); err != nil {
		return nil, err
	}
	if c.pass, err = compile("pass", c.Pass); err != nil {
		return nil, err
	}
	if c.fail, err = compile("fail", c.Fail); err != nil {
		return nil, err
	}
	if c.ready, err = regexp.Compile(c.LinuxReady); err != nil || c.LinuxReady == "" {
		return nil, fmt.Errorf("config: linux_ready %q: %v", c.LinuxReady, err)
	}
	if !reUnit.MatchString(c.PowerUnit) {
		return nil, fmt.Errorf("config: power_unit %q must be a .service name with one %%s", c.PowerUnit)
	}
	if !reHost.MatchString(c.BoardHost) {
		return nil, fmt.Errorf("config: board_host %q is not user@host", c.BoardHost)
	}
	if c.Agent != "" && !reHost.MatchString(c.Agent) {
		return nil, fmt.Errorf("config: agent %q is not user@host", c.Agent)
	}
	if strings.ContainsAny(c.AgentProxy, "\r\n") {
		return nil, fmt.Errorf("config: agent_proxy must be one line")
	}
	if c.AgentTimeout.D() < time.Minute {
		return nil, fmt.Errorf("config: agent_timeout %v is too short", c.AgentTimeout.D())
	}
	if _, err := board.JobScript(c.Board(), "check"); err != nil {
		return nil, fmt.Errorf("config: boot_args, load_cmd, kernel_addr, fdt_addr, board_dir or dtb: %w", err)
	}
	if c.userlandFail, err = compile("userland_fail", c.UserlandFail); err != nil {
		return nil, err
	}
	ub := c.Board()
	ub.BootArgs = c.UserlandBootArgs
	if _, err := board.JobScript(ub, "check"); err != nil {
		return nil, fmt.Errorf("config: userland_boot_args: %w", err)
	}
	if !filepath.IsAbs(c.UserlandDir) {
		return nil, fmt.Errorf("config: userland_dir %q is not absolute", c.UserlandDir)
	}
	if c.UserlandTimeout.D() < 30*time.Second {
		return nil, fmt.Errorf("config: userland_timeout %v is too short", c.UserlandTimeout.D())
	}
	return &c, nil
}

func compile(name string, pats []string) ([]*regexp.Regexp, error) {
	if len(pats) == 0 {
		return nil, fmt.Errorf("config: %s needs at least one pattern", name)
	}
	var res []*regexp.Regexp
	for _, p := range pats {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("config: %s: %w", name, err)
		}
		res = append(res, re)
	}
	return res, nil
}

// UserlandFailures are the agent's failure patterns for userland jobs.
func (c *Config) UserlandFailures() []*regexp.Regexp { return c.userlandFail }

func (c *Config) Owner() string { o, _, _ := strings.Cut(c.Repo, "/"); return o }
func (c *Config) Name() string  { _, n, _ := strings.Cut(c.Repo, "/"); return n }

// Board returns the board's configuration.
func (c *Config) Board() board.Config {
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

// A Stanza is a target of the configuration: its style of boot, and the
// keys that the style reads.
type Stanza struct {
	Style  string
	Params map[string]json.RawMessage
}

// labKeys are the keys of a board: where it is, how it is powered and
// reached, and what it is given.
var labKeys = map[string]bool{
	"serial": true, "baud": true, "board_host": true, "ssh_key": true, "known_hosts": true, "board_dir": true,
	"dtb": true, "power_unit": true, "boot_args": true, "load_cmd": true, "kernel_addr": true, "fdt_addr": true,
	"off_time": true, "job_timeout": true, "linger": true, "linux_timeout": true, "recover_tries": true,
	"linux_ready": true, "pass": true, "fail": true,
}

// Board is the target of the file's own keys.
const Board = "bvf"

var reTarget = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func stanzas(raw map[string]json.RawMessage) (map[string]Stanza, error) {
	m := map[string]Stanza{}
	for name, b := range raw {
		what := "config: targets." + name
		switch {
		case !reTarget.MatchString(name):
			return nil, fmt.Errorf("config: target name %q is not lowercase letters, digits, - and _", name)
		case name == Board:
			return nil, fmt.Errorf("%s: %s is the lab's board, the keys of this file", what, Board)
		}
		var params map[string]json.RawMessage
		if err := json.Unmarshal(b, &params); err != nil || params == nil {
			return nil, fmt.Errorf("%s: want an object with a style", what)
		}
		var style string
		if err := json.Unmarshal(params["style"], &style); err != nil || style == "" {
			return nil, fmt.Errorf("%s: style is required, a name such as qemu", what)
		}
		delete(params, "style")
		m[name] = Stanza{Style: style, Params: params}
	}
	return m, nil
}

// Stanzas are the targets of the file, by name.
func (c *Config) Stanzas() map[string]Stanza { return c.stanzas }

// Lab returns the configuration of the board that the stanza of a U-Boot
// target describes: the defaults with the stanza's keys over them.  The
// stanza must say which board it is, since a board that two names share
// would be used by both.
func Lab(name string, params map[string]json.RawMessage) (*Config, error) {
	what := "config: targets." + name
	for _, k := range []string{"serial", "board_host", "power_unit"} {
		if _, ok := params[k]; !ok {
			return nil, fmt.Errorf("%s: %s is required: it says which board this is", what, k)
		}
	}
	for k := range params {
		if !labKeys[k] {
			return nil, fmt.Errorf("%s: %s is not a key of a board", what, k)
		}
	}
	c, err := parseKeys(params)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", what, strings.TrimPrefix(err.Error(), "config: "))
	}
	return c, nil
}
