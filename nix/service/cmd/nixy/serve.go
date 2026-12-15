package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"nixy/internal/boardexec"
	"nixy/internal/config"
	"nixy/internal/controller"
	"nixy/internal/github"
	"nixy/internal/kernelimg"
	"nixy/internal/state"
	"nixy/internal/target"
)

var limits = kernelimg.Limits{
	MaxZip:     1 << 30,
	MaxTarball: 4 << 30,
	MaxKernel:  32 << 20,
	MaxEntries: 200000,
}

func newClient(cfg *config.Config) (*github.Client, error) {
	pem, err := os.ReadFile(cfg.PrivateKey)
	if err != nil {
		return nil, err
	}
	key, err := github.ParsePrivateKey(pem)
	if err != nil {
		return nil, err
	}
	ua := "nixy (" + cfg.Repo + ")"
	auth := &github.AppAuth{Issuer: cfg.AppID, Key: key, InstallationID: cfg.InstallationID,
		Owner: cfg.Owner(), Repo: cfg.Name(), UserAgent: ua, BaseURL: cfg.APIURL, HTTP: &http.Client{Timeout: time.Minute}}
	return &github.Client{BaseURL: cfg.APIURL, Owner: cfg.Owner(), Repo: cfg.Name(), UserAgent: ua, Auth: auth,
		HTTP: &http.Client{Timeout: 10 * time.Minute}}, nil
}

func policy(cfg *config.Config) controller.Policy {
	return controller.Policy{Repo: cfg.Repo, AllowForks: cfg.AllowForks, MaxAge: cfg.MaxAge.D(),
		RetestCommand: cfg.RetestCommand, Trusted: cfg.Trusted}
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", configPath(), "configuration `file`")
	fs.Parse(args)
	cfg, err := loadService(*cfgPath)
	if err != nil {
		return err
	}
	log := journal()
	gh, err := newClient(cfg)
	if err != nil {
		return err
	}
	t, err := target.Find(cfg, cfg.Target, nil, log)
	if err != nil {
		return err
	}
	if cfg.Userland && !t.Userland {
		return fmt.Errorf("config: userland: target %s boots no root: an agent's board does", t.Name)
	}
	l, err := target.Lock(filepath.Join(cfg.StateDir, "serve.lock"), "the service")
	if err != nil {
		return err
	}
	defer l.Close()
	if t.Lock != "" {
		tl, err := target.Lock(t.Lock, t.Name)
		if err != nil {
			return err
		}
		defer tl.Close()
	}
	st, err := state.Load(filepath.Join(cfg.StateDir, "state.json"))
	if err != nil {
		return err
	}
	b, closeBoard, err := t.Open(false)
	if err != nil {
		return err
	}
	defer closeBoard()

	x := &boardexec.Executor{Board: b, Tarball: cfg.Tarball, Kernel: cfg.Kernel, Limits: limits,
		Userland: cfg.Userland, LogDir: filepath.Join(cfg.StateDir, "logs"), Log: log}
	r := &controller.Runner{
		GH: gh, Exec: x, State: st,
		CheckName: cfg.CheckName, ArtifactPrefix: cfg.ArtifactPrefix, MaxArtifact: limits.MaxZip,
		WorkDir: filepath.Join(cfg.StateDir, "tmp"), CommentOnPR: cfg.CommentOnPR, MaxTries: 2, Now: time.Now, Log: log,
	}
	s := &controller.Service{GH: gh, Runner: r, Policy: policy(cfg), Workflow: cfg.Workflow,
		Interval: cfg.PollInterval.D(), BrokenDelay: 15 * time.Minute, Keep: 30 * 24 * time.Hour}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("config", "target", t.Name, "style", t.Style, "repo", cfg.Repo, "workflow", cfg.Workflow, "kernel", cfg.Kernel, "check", cfg.CheckName, "userland", cfg.Userland)
	err = s.Run(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// plan shows what the service would queue now, changing nothing.
func plan(args []string) error {
	fs := flag.NewFlagSet("plan", flag.ExitOnError)
	cfgPath := fs.String("config", configPath(), "configuration `file`")
	fs.Parse(args)
	cfg, err := loadService(*cfgPath)
	if err != nil {
		return err
	}
	gh, err := newClient(cfg)
	if err != nil {
		return err
	}
	st, err := state.Load(filepath.Join(cfg.StateDir, "state.json"))
	if err != nil {
		return err
	}
	ctx := context.Background()
	now := time.Now().UTC()
	runs, err := gh.ListRuns(ctx, cfg.Workflow, github.RunFilter{Status: "completed", CreatedSince: now.Add(-cfg.MaxAge.D())})
	if err != nil {
		return err
	}
	prs, err := gh.ListOpenPRs(ctx)
	if err != nil {
		return err
	}
	since := st.CommentsSince
	if since.IsZero() {
		since = now.Add(-cfg.MaxAge.D())
	}
	comments, err := gh.ListIssueComments(ctx, since)
	if err != nil {
		return err
	}
	fmt.Printf("%d completed runs, %d open pull requests, %d comments since %v; %d jobs in state\n",
		len(runs), len(prs), len(comments), since.Format(time.RFC3339), len(st.Jobs))
	p := controller.Plan(runs, prs, comments, st, policy(cfg), now)
	for _, j := range p.New {
		fmt.Printf("queue  %-22s %.12s %-8s %s pr=%d %s\n", j.Key, j.SHA, j.Event, j.Branch, j.PR, j.RunURL)
	}
	for _, j := range p.Rejected {
		fmt.Printf("refuse %-22s pr=%d: %s\n", j.Key, j.PR, j.Reason)
	}
	return nil
}
