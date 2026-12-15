package config

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// minimal is what a service needs: the rest is the defaults.
const minimal = `{
	"repo": "o/r",
	"app_id": "123",
	"kernel": "riscv64/9k",
	"check_name": "Board",
	"artifact_prefix": "root-",
	"tarball": "root.tar.gz",
	"target": "b"
}`

// service is minimal with more keys.
func service(more string) string {
	return strings.TrimSuffix(minimal, "}") + "," + more + "}"
}

func TestDefaults(t *testing.T) {
	c, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	if c.Owner() != "o" || c.Name() != "r" {
		t.Errorf("repo split: %q %q", c.Owner(), c.Name())
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"workflow", c.Workflow, "kernel.yml"},
		{"private key", c.PrivateKey, "/etc/nixy/app.pem"},
		{"allow forks", c.AllowForks, true},
		{"max age", c.MaxAge.D(), 72 * time.Hour},
		{"poll", c.PollInterval.D(), time.Minute},
		{"retest", c.RetestCommand, "/nixy retest"},
		{"trusted", strings.Join(c.Trusted, ","), "OWNER,MEMBER,COLLABORATOR"},
		{"userland", c.Userland, false},
		{"userland dir", c.UserlandDir, "/var/lib/nixy/userland"},
		{"userland test", c.UserlandTest, "/usr/glenda/bin/rc/smoke"},
		{"userland timeout", c.UserlandTimeout.D(), 5 * time.Minute},
		{"userland fail", len(c.UserlandFailures()), 4},
	}
	for _, k := range checks {
		if k.got != k.want {
			t.Errorf("%s = %v, want %v", k.name, k.got, k.want)
		}
	}
}

func TestOverridesAndDurations(t *testing.T) {
	c, err := Parse([]byte(service(`"allow_forks":false,"max_age":"90m","userland_timeout":"3m30s"`)))
	if err != nil {
		t.Fatal(err)
	}
	if c.AllowForks || c.MaxAge.D() != 90*time.Minute || c.UserlandTimeout.D() != 210*time.Second {
		t.Errorf("%+v", c)
	}
}

func TestRejects(t *testing.T) {
	for _, tc := range []struct{ json, want string }{
		{strings.Replace(minimal, `"repo": "o/r",`, "", 1), "repo"},
		{strings.Replace(minimal, `"o/r"`, `"nope"`, 1), "repo"},
		{strings.Replace(minimal, `"app_id": "123",`, "", 1), "app_id"},
		{strings.Replace(minimal, `"kernel": "riscv64/9k",`, "", 1), "kernel"},
		{strings.Replace(minimal, `"check_name": "Board",`, "", 1), "check_name"},
		{strings.Replace(minimal, `"artifact_prefix": "root-",`, "", 1), "artifact_prefix"},
		{strings.Replace(minimal, `"tarball": "root.tar.gz",`, "", 1), "tarball"},
		{strings.Replace(minimal, `,
	"target": "b"`, "", 1), "target is required"},
		{strings.Replace(minimal, `"target": "b"`, `"target": "B b"`, 1), "target"},
		{service(`"api_url":"http://evil.example"`), "api_url"},
		{service(`"max_age":"soon"`), "max_age"},
		{service(`"typo_field":1`), "typo_field"},
		{service(`"serial":"/dev/ttyUSB0"`), "serial"},
		{service(`"agent":"x@y"`), "agent"},
		{service(`"poll_interval":"1s"`), "poll_interval"},
		{service(`"userland_fail":["("]`), "userland_fail"},
		{service(`"userland_source":"https://x"`), "userland_source"},
		{service(`"userland_boot_args":"console=0"`), "userland_boot_args"},
		{service(`"userland_dir":"rel"`), "userland_dir"},
		{service(`"userland_timeout":"5s"`), "userland_timeout"},
	} {
		_, err := Parse([]byte(tc.json))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want mention of %q", tc.json, err, tc.want)
		}
	}
}

func TestLocalModeNeedsNothing(t *testing.T) {
	c, err := ParseLocal([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Target != "" || len(c.Stanzas()) != 0 || c.StateDir == "" {
		t.Errorf("%+v", c)
	}
}

const withTargets = `{"target":"b2",
	"targets":{
		"vm":{"style":"qemu","arch":"riscv64"},
		"b2":{"style":"uboot","serial":"/dev/ttyUSB1","board_host":"lab@h2","power_unit":"b2-power@%s.service","boot_args":"console=0 x=1"}
	}}`

func TestTargets(t *testing.T) {
	c, err := ParseLocal([]byte(withTargets))
	if err != nil {
		t.Fatal(err)
	}
	st := c.Stanzas()
	if len(st) != 2 || st["vm"].Style != "qemu" || st["b2"].Style != "uboot" || c.Target != "b2" {
		t.Fatalf("stanzas %+v, target %q", st, c.Target)
	}
	if _, ok := st["vm"].Params["style"]; ok {
		t.Errorf("style is among the keys of the style: %v", st["vm"].Params)
	}
	var v struct {
		Arch string `json:"arch"`
	}
	if err := Decode("vm", st["vm"].Params, &v); err != nil || v.Arch != "riscv64" {
		t.Errorf("arch %q, err %v", v.Arch, err)
	}
	if err := Decode("vm", map[string]json.RawMessage{"archh": []byte(`"x"`)}, &v); err == nil || !strings.Contains(err.Error(), "archh") {
		t.Errorf("a key that the style lacks: err = %v", err)
	}
	c, err = Parse([]byte(minimal))
	if err != nil || len(c.Stanzas()) != 0 {
		t.Errorf("no targets: %v, %v", c.Stanzas(), err)
	}
}

func TestTargetsReject(t *testing.T) {
	for _, tc := range []struct{ targets, want string }{
		{`{"Vm":{"style":"qemu"}}`, "lowercase"},
		{`{"a b":{"style":"qemu"}}`, "lowercase"},
		{`{"vm":{}}`, "style"},
		{`{"vm":{"style":""}}`, "style"},
		{`{"vm":{"style":7}}`, "style"},
		{`{"vm":"qemu"}`, "object"},
		{`{"vm":null}`, "object"},
		{`[]`, "targets"},
	} {
		_, err := ParseLocal([]byte(`{"targets":` + tc.targets + `}`))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want mention of %q", tc.targets, err, tc.want)
		}
	}
}

func TestLab(t *testing.T) {
	c, err := ParseLocal([]byte(withTargets))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseLab("b2", c.Stanzas()["b2"].Params)
	if err != nil {
		t.Fatal(err)
	}
	if b.Serial != "/dev/ttyUSB1" || b.BoardHost != "lab@h2" || b.PowerUnit != "b2-power@%s.service" || b.BootArgs != "console=0 x=1" {
		t.Errorf("board %+v", b)
	}
	if b.BoardDir != "bvf/" || b.Baud != 115200 || b.UserlandArgs != "" {
		t.Errorf("defaults: %q %d %q", b.BoardDir, b.Baud, b.UserlandArgs)
	}
	bc := b.Board()
	if bc.BootArgs != "console=0 x=1" || bc.JobTimeout != 2*time.Minute || !bc.LinuxReady.MatchString("BeagleV login: ") || bc.Pass == nil {
		t.Errorf("board config %+v", bc)
	}
}

func TestLabRejects(t *testing.T) {
	base := `"serial":"/dev/ttyUSB1","board_host":"lab@h","power_unit":"p@%s.service"`
	for _, tc := range []struct{ params, want string }{
		{`"serial":"/dev/ttyUSB1","board_host":"lab@h"`, "power_unit is required"},
		{`"serial":"/dev/ttyUSB1","power_unit":"p@%s.service"`, "board_host is required"},
		{`"board_host":"lab@h","power_unit":"p@%s.service"`, "serial is required"},
		{base + `,"repo":"a/b"`, "repo"},
		{base + `,"typo":1`, "typo"},
		{base + `,"baud":"fast"`, "baud"},
		{base + `,"pass":["("]`, "targets.b: config: pass"},
		{base + `,"pass":[]`, "pass"},
		{base + `,"boot_args":"a;b"`, "targets.b: boot_args"},
		{base + `,"userland_boot_args":"a;b"`, "targets.b: userland_boot_args"},
		{base + `,"root_addr":"lab-host"`, "root_addr"},
		{base + `,"root_addr":"::1"`, "root_addr"},
		{base + `,"load_cmd":"load mmc 0:2; reset"`, "load_cmd"},
		{base + `,"power_unit":"x.service"`, "power_unit"},
		{base + `,"board_host":"-oProxyCommand=x"`, "targets.b: board_host"},
	} {
		var params map[string]json.RawMessage
		if err := json.Unmarshal([]byte("{"+tc.params+"}"), &params); err != nil {
			t.Fatal(err)
		}
		_, err := ParseLab("b", params)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want mention of %q", tc.params, err, tc.want)
		}
	}
}

func TestRootAddrMakesTheUserlandCommandLine(t *testing.T) {
	params := map[string]json.RawMessage{"serial": []byte(`"/dev/x"`), "board_host": []byte(`"lab@h"`),
		"power_unit": []byte(`"p@%s.service"`), "root_addr": []byte(`"192.168.7.1"`)}
	b, err := ParseLab("b", params)
	if err != nil {
		t.Fatal(err)
	}
	if want := "console=0 nobootprompt=tcp fs=192.168.7.1 auth=192.168.7.1 user=glenda service=terminal"; b.UserlandArgs != want {
		t.Errorf("userland_boot_args %q", b.UserlandArgs)
	}
	params["userland_boot_args"] = []byte(`"console=0 fs=192.168.7.1"`)
	if b, err = ParseLab("b", params); err != nil || b.UserlandArgs != "console=0 fs=192.168.7.1" {
		t.Errorf("given: %q, %v", b.UserlandArgs, err)
	}
}
