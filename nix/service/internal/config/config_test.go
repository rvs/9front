package config

import (
	"strings"
	"testing"
	"time"
)

const minimal = `{
	"repo": "aifoundry-org/9front",
	"app_id": "123",
	"kernel": "riscv64/9bvf"
}`

func TestDefaults(t *testing.T) {
	c, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	if c.Owner() != "aifoundry-org" || c.Name() != "9front" {
		t.Errorf("repo split: %q %q", c.Owner(), c.Name())
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"workflow", c.Workflow, "kernel.yml"},
		{"artifact prefix", c.ArtifactPrefix, "9front-riscv64-"},
		{"tarball", c.Tarball, "riscv64.tar.gz"},
		{"private key", c.PrivateKey, "/etc/bvf-lab/app.pem"},
		{"check name", c.CheckName, "BeagleV-Fire"},
		{"allow forks", c.AllowForks, true},
		{"max age", c.MaxAge.D(), 72 * time.Hour},
		{"poll", c.PollInterval.D(), time.Minute},
		{"baud", c.Baud, 115200},
		{"board dir", c.BoardDir, "bvf/"},
		{"board host", c.BoardHost, "bvflab@10.45.0.60"},
		{"kernel addr", c.KernelAddr, "0x80200000"},
		{"recover tries", c.RecoverTries, 3},
		{"power unit", c.PowerUnit, "bvf-power@%s.service"},
		{"job timeout", c.JobTimeout.D(), 2 * time.Minute},
		{"linux ready", c.LinuxReady, "login:"},
		{"pass", strings.Join(c.Pass, "|"), "bootargs is"},
		{"fail", strings.Join(c.Fail, "|"), "panic: "},
		{"retest", c.RetestCommand, "/bvf-lab retest"},
		{"trusted", strings.Join(c.Trusted, ","), "OWNER,MEMBER,COLLABORATOR"},
		{"userland", c.Userland, false},
		{"userland source", c.UserlandSource, ""},
		{"userland dir", c.UserlandDir, "/var/lib/bvf-lab/userland"},
		{"userland boot args", c.UserlandBootArgs, "console=0 nobootprompt=tcp fs=10.45.0.1 auth=10.45.0.1 user=glenda service=terminal"},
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
	c, err := Parse([]byte(`{"repo":"a/b","app_id":"1","kernel":"k","allow_forks":false,
		"max_age":"90m","job_timeout":"3m30s","pass":["X"],"boot_args":"console=0 x=1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.AllowForks || c.MaxAge.D() != 90*time.Minute || c.JobTimeout.D() != 210*time.Second {
		t.Errorf("%+v", c)
	}
	if len(c.Pass) != 1 || c.Pass[0] != "X" || c.Fail[0] != "panic: " {
		t.Errorf("pass %q fail %q", c.Pass, c.Fail)
	}
	b := c.Board()
	if b.BootArgs != "console=0 x=1" || b.JobTimeout != 210*time.Second || !b.LinuxReady.MatchString("BeagleV login: ") {
		t.Errorf("board config %+v", b)
	}
}

func TestRejects(t *testing.T) {
	for _, tc := range []struct{ json, want string }{
		{`{"app_id":"1","kernel":"k"}`, "repo"},
		{`{"repo":"nope","app_id":"1","kernel":"k"}`, "repo"},
		{`{"repo":"a/b","kernel":"k"}`, "app_id"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","api_url":"http://evil.example"}`, "api_url"},
		{`{"repo":"a/b","app_id":"1"}`, "kernel"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","max_age":"soon"}`, "max_age"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","pass":["("]}`, "pass"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","pass":[]}`, "pass"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","boot_args":"a;b"}`, "boot_args"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","power_unit":"x.service"}`, "power_unit"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","load_cmd":"load mmc 0:2; reset"}`, "load_cmd"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","board_host":"-oProxyCommand=x"}`, "board_host"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","agent":"-oProxyCommand=x"}`, "agent"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","agent_proxy":"a\nb"}`, "agent_proxy"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","agent_timeout":"5s"}`, "agent_timeout"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","typo_field":1}`, "typo_field"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","poll_interval":"1s"}`, "poll_interval"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","userland_fail":["("]}`, "userland_fail"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","userland":true}`, "userland needs an agent"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","userland_source":"http://x"}`, "userland_source"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","userland_source":"https://x","userland_boot_args":"a;b"}`, "userland_boot_args"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","userland_source":"https://x","userland_dir":"rel"}`, "userland_dir"},
		{`{"repo":"a/b","app_id":"1","kernel":"k","userland_source":"https://x","userland_timeout":"5s"}`, "userland_timeout"},
	} {
		_, err := Parse([]byte(tc.json))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want mention of %q", tc.json, err, tc.want)
		}
	}
}

func TestUserlandGoesThroughTheAgent(t *testing.T) {
	c, err := Parse([]byte(`{"repo":"a/b","app_id":"1","kernel":"k","userland":true,"agent":"bvflab@aifoundry1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Userland {
		t.Errorf("userland not set: %+v", c)
	}
}

func TestLocalModeNeedsNoGitHub(t *testing.T) {
	c, err := ParseLocal([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Serial == "" || c.BoardHost == "" {
		t.Errorf("%+v", c)
	}
}
