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

	// Target is the machine of the service and of the agent, and the
	// one nixy boot boots unless told another.
	Target string `json:"target"`

	SpoolDir        string   `json:"spool_dir"` // the agent's
	StateDir        string   `json:"state_dir"`
	UserlandDir     string   `json:"userland_dir"`  // roots and the served root link
	UserlandTest    string   `json:"userland_test"` // rc command the booted system runs
	UserlandTimeout Duration `json:"userland_timeout"`
	UserlandFail    []string `json:"userland_fail"` // besides the tests' own failure

	// Targets are the machines that nixy boot, the service and the
	// agent boot: each is an object whose style says how the machine
	// boots and whose other keys are that style's.  See package target.
	Targets map[string]json.RawMessage `json:"targets"`

	userlandFail []*regexp.Regexp
	stanzas      map[string]Stanza
}

func defaults() Config {
	return Config{
		APIURL:        "https://api.github.com",
		Workflow:      "kernel.yml",
		PrivateKey:    "/etc/nixy/app.pem",
		AllowForks:    true,
		MaxAge:        Duration(72 * time.Hour),
		PollInterval:  Duration(time.Minute),
		RetestCommand: "/nixy retest",
		Trusted:       []string{"OWNER", "MEMBER", "COLLABORATOR"},

		SpoolDir:        "/var/lib/nixy/spool",
		StateDir:        "/var/lib/nixy",
		UserlandDir:     "/var/lib/nixy/userland",
		UserlandTest:    "/usr/glenda/bin/rc/smoke",
		UserlandTimeout: Duration(5 * time.Minute),
		UserlandFail:    []string{"panic: ", "bootargs is", "address is", `user\[`},
	}
}

var reHost = regexp.MustCompile(`^[a-z_][a-z0-9_-]*@[A-Za-z0-9.-]+$`)

// IsHost says whether s is an ssh destination user@host that ssh cannot
// take for an option.
func IsHost(s string) bool { return reHost.MatchString(s) }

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
	case c.PollInterval.D() < 10*time.Second:
		return nil, fmt.Errorf("config: poll_interval %v is too short", c.PollInterval.D())
	case c.MaxAge.D() <= 0:
		return nil, fmt.Errorf("config: max_age must be positive")
	}
	for k, v := range map[string]string{"app_id": c.AppID, "kernel": c.Kernel, "check_name": c.CheckName,
		"artifact_prefix": c.ArtifactPrefix, "tarball": c.Tarball, "target": c.Target} {
		if v == "" {
			return nil, fmt.Errorf("config: %s is required", k)
		}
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
	c := defaults()
	if err := Decode("config", raw, &c); err != nil {
		return nil, err
	}
	var err error
	if c.stanzas, err = stanzas(c.Targets); err != nil {
		return nil, err
	}
	if c.Target != "" && !reTarget.MatchString(c.Target) {
		return nil, fmt.Errorf("config: target %q is not the name of a target", c.Target)
	}
	if c.userlandFail, err = compile("userland_fail", c.UserlandFail); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(c.UserlandDir) {
		return nil, fmt.Errorf("config: userland_dir %q is not absolute", c.UserlandDir)
	}
	if c.UserlandTimeout.D() < 30*time.Second {
		return nil, fmt.Errorf("config: userland_timeout %v is too short", c.UserlandTimeout.D())
	}
	return &c, nil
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

// A Stanza is a target of the configuration: its style of boot, and the
// keys that the style reads.
type Stanza struct {
	Style  string
	Params map[string]json.RawMessage
}

var reTarget = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func stanzas(raw map[string]json.RawMessage) (map[string]Stanza, error) {
	m := map[string]Stanza{}
	for name, b := range raw {
		what := "config: targets." + name
		switch {
		case !reTarget.MatchString(name):
			return nil, fmt.Errorf("config: target name %q is not lowercase letters, digits, - and _", name)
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
