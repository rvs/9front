package target

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"nixy/internal/agent"
	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/kernelimg"
	"nixy/internal/sshcmd"
)

// agentKeys are the keys of an agent stanza.
type agentKeys struct {
	Host       string          `json:"host" doc:"ssh destination of the agent's account, user@host; required"`
	Key        string          `json:"key" doc:"ssh key file for host"`
	KnownHosts string          `json:"known_hosts" doc:"known_hosts file for host"`
	Proxy      string          `json:"proxy" doc:"ssh ProxyCommand, if any"`
	Timeout    config.Duration `json:"timeout" doc:"from submission to report"`
}

func agentDefaults() agentKeys {
	return agentKeys{
		Key:        "/etc/nixy/agent_ed25519",
		KnownHosts: "/etc/nixy/agent_known_hosts",
		Timeout:    config.Duration(20 * time.Minute),
	}
}

var agentStyle = Style{
	Name: "agent",
	Doc:  "a board of another host, which its nixy agent boots: jobs are spooled to it over ssh",
	Keys: func(what string, params map[string]json.RawMessage) ([]config.Key, error) {
		p := agentDefaults()
		err := config.Decode(what, params, &p)
		return config.Keys(&p, nil), err
	},
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		p := agentDefaults()
		what := "config: targets." + name
		if err := config.Decode(what, params, &p); err != nil {
			return nil, err
		}
		switch {
		case p.Host == "":
			return nil, fmt.Errorf("%s: host is required", what)
		case !config.IsHost(p.Host):
			return nil, fmt.Errorf("%s: host %q is not user@host", what, p.Host)
		case strings.ContainsAny(p.Proxy, "\r\n"):
			return nil, fmt.Errorf("%s: proxy must be one line", what)
		case p.Timeout.D() < time.Minute:
			return nil, fmt.Errorf("%s: timeout %v is too short", what, p.Timeout.D())
		}
		t := &Target{Userland: true, Script: true, Check: kernelimg.Validate}
		t.open = func(bool) (boot.Runner, func(), error) { return dial(p, t.log), nil, nil }
		return t, nil
	},
}

// dial is the agent of the stanza p, which jobs are asked of over ssh.
func dial(p agentKeys, log *slog.Logger) *agent.Client {
	ssh := &sshcmd.Client{Host: p.Host, Key: p.Key, KnownHosts: p.KnownHosts,
		Timeout: 2 * time.Minute, Retries: 5, RetryDelay: 15 * time.Second}
	if p.Proxy != "" {
		ssh.Options = []string{"ProxyCommand=" + p.Proxy}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &agent.Client{Remote: ssh, Poll: 10 * time.Second, Timeout: p.Timeout.D(),
		HealthWait: 15 * time.Minute, Log: log}
}
