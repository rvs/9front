// Package sshcmd runs commands on a host through an account whose
// forced command reads them from SSH_ORIGINAL_COMMAND.
package sshcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Client struct {
	Host       string   // user@host
	Key        string   // identity file
	KnownHosts string   // the only known hosts file
	Options    []string // more -o options, e.g. "ProxyCommand=..."
	Command    string   // default "ssh"
	Timeout    time.Duration
	Retries    int // attempts when ssh cannot connect or times out
	RetryDelay time.Duration
}

// Run runs args on the host, with stdin if not nil, and returns what
// it printed on standard output.  Commands must be safe to repeat:
// one that timed out is run again.
func (c *Client) Run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	var (
		out   []byte
		err   error
		retry bool
	)
	for i := range max(1, c.Retries) {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(c.RetryDelay):
			}
		}
		out, retry, err = c.once(ctx, stdin, args)
		if err == nil || !retry || ctx.Err() != nil {
			break
		}
	}
	return out, err
}

// once runs ssh; retry reports a failure to connect (ssh's status
// 255) or a timeout.
func (c *Client) once(ctx context.Context, stdin []byte, args []string) ([]byte, bool, error) {
	actx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	name := c.Command
	if name == "" {
		name = "ssh"
	}
	sa := []string{
		"-o", "BatchMode=yes",
		"-o", "IdentitiesOnly=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "ConnectTimeout=20",
		"-o", "ServerAliveInterval=5",
		"-o", "ServerAliveCountMax=3",
		"-F", "none",
	}
	if c.Key != "" {
		sa = append(sa, "-i", c.Key)
	}
	if c.KnownHosts != "" {
		sa = append(sa, "-o", "UserKnownHostsFile="+c.KnownHosts)
	}
	for _, o := range c.Options {
		sa = append(sa, "-o", o)
	}
	sa = append(sa, "--", c.Host)
	sa = append(sa, args...)
	cmd := exec.CommandContext(actx, name, sa...)
	cmd.WaitDelay = time.Second
	// ssh runs ProxyCommand with $SHELL, which for a service account
	// is often nologin
	cmd.Env = append(os.Environ(), "SHELL=/bin/sh")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	verb := strings.Join(args, " ")
	if actx.Err() != nil && ctx.Err() == nil {
		return nil, true, fmt.Errorf("%s %s: timed out after %v", c.Host, verb, c.Timeout)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		var ee *exec.ExitError
		retry := errors.As(err, &ee) && ee.ExitCode() == 255
		return nil, retry, fmt.Errorf("%s %s: %v: %s", c.Host, verb, err, msg)
	}
	return stdout.Bytes(), false, nil
}
