package sshcmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake writes a script standing in for ssh.
func fake(t *testing.T, body string) (*Client, string) {
	dir := t.TempDir()
	script := filepath.Join(dir, "ssh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nD="+dir+"\n"+body), 0755); err != nil {
		t.Fatal(err)
	}
	return &Client{Host: "u@h", Key: "/k", KnownHosts: "/kh", Options: []string{"ProxyCommand=tc %h"},
		Command: script, Timeout: 5 * time.Second, Retries: 1}, dir
}

func TestRunPassesArgsAndStdinAndReturnsStdout(t *testing.T) {
	c, dir := fake(t, "printf '%s\\n' \"$@\" >$D/args\ncat >$D/stdin\necho out\necho noise >&2\n")
	out, err := c.Run(context.Background(), []byte("IN"), "status", "abc")
	if err != nil || string(out) != "out\n" {
		t.Fatalf("%q %v", out, err)
	}
	args, _ := os.ReadFile(dir + "/args")
	a := string(args)
	for _, want := range []string{"-i\n/k\n", "UserKnownHostsFile=/kh\n", "-o\nProxyCommand=tc %h\n", "BatchMode=yes", "--\nu@h\nstatus\nabc\n"} {
		if !strings.Contains(a, want) {
			t.Errorf("args lack %q:\n%s", want, a)
		}
	}
	if in, _ := os.ReadFile(dir + "/stdin"); string(in) != "IN" {
		t.Errorf("stdin %q", in)
	}
}

func TestErrorsCarryStderr(t *testing.T) {
	c, _ := fake(t, "echo out\necho 'refused: no' >&2\nexit 2\n")
	_, err := c.Run(context.Background(), nil, "x")
	if err == nil || !strings.Contains(err.Error(), "refused: no") {
		t.Fatal(err)
	}
}

func TestOnlyConnectionFailuresAreRetried(t *testing.T) {
	c, dir := fake(t, "echo x >>$D/n\n[ $(wc -l <$D/n) -ge 3 ] || exit 255\necho ok\n")
	c.Retries, c.RetryDelay = 3, time.Millisecond
	if out, err := c.RunRetry(context.Background(), nil, "x"); err != nil || string(out) != "ok\n" {
		t.Fatalf("%q %v", out, err)
	}
	c, dir = fake(t, "echo x >>$D/n\nexit 1\n")
	c.Retries, c.RetryDelay = 3, time.Millisecond
	c.RunRetry(context.Background(), nil, "x")
	if n, _ := os.ReadFile(dir + "/n"); len(n) != 2 {
		t.Fatalf("ran %d times", len(n)/2)
	}
}

func TestTimeoutIsRetriedButCancelIsNot(t *testing.T) {
	c, dir := fake(t, "echo x >>$D/n\nexec sleep 10\n")
	c.Timeout, c.Retries, c.RetryDelay = 200*time.Millisecond, 2, time.Millisecond
	_, err := c.RunRetry(context.Background(), nil, "x")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatal(err)
	}
	if n, _ := os.ReadFile(dir + "/n"); len(n) != 4 {
		t.Fatalf("ran %d times", len(n)/2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	c.Timeout = 5 * time.Second
	os.Remove(dir + "/n")
	if _, err := c.RunRetry(ctx, nil, "x"); err == nil {
		t.Fatal("no error")
	}
	if n, _ := os.ReadFile(dir + "/n"); len(n) != 2 {
		t.Fatalf("ran %d times after cancel", len(n)/2)
	}
}

func TestRunDoesNotRepeatAnAmbiguousCommand(t *testing.T) {
	c, dir := fake(t, "echo x >>$D/n\nexit 255\n")
	c.Retries, c.RetryDelay = 3, time.Millisecond
	if _, err := c.Run(context.Background(), nil, "side-effect"); err == nil {
		t.Fatal("succeeded")
	}
	if n, _ := os.ReadFile(dir + "/n"); len(n) != 2 {
		t.Fatalf("ran %d times", len(n)/2)
	}
	c, dir = fake(t, "echo x >>$D/n\nexec sleep 10\n")
	c.Timeout, c.Retries, c.RetryDelay = 200*time.Millisecond, 3, time.Millisecond
	if _, err := c.Run(context.Background(), nil, "side-effect"); err == nil {
		t.Fatal("succeeded")
	}
	if n, _ := os.ReadFile(dir + "/n"); len(n) != 2 {
		t.Fatalf("ran %d times after a timeout", len(n)/2)
	}
}

func TestProxyCommandGetsAWorkingShell(t *testing.T) {
	t.Setenv("SHELL", "/usr/sbin/nologin")
	c, _ := fake(t, "echo $SHELL\n")
	if out, err := c.Run(context.Background(), nil, "x"); err != nil || string(out) != "/bin/sh\n" {
		t.Fatalf("%q %v", out, err)
	}
}
