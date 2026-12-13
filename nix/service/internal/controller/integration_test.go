package controller

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bvflab/internal/console"
	"bvflab/internal/github"
	"bvflab/internal/githubtest"
	"bvflab/internal/state"
)

// TestServiceAgainstFakeGitHub runs the service with the real client
// against an in-memory GitHub, a fake board, and real time.
func TestServiceAgainstFakeGitHub(t *testing.T) {
	kern := kernelBytes(t)
	created := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	gs := &githubtest.Server{Owner: "o", Repo: "r", InstallationID: 42,
		Runs: []githubtest.Run{
			{ID: 10, RunAttempt: 1, Event: "push", Status: "completed", Conclusion: "success", HeadSHA: "aaa", HeadBranch: "main", CreatedAt: created},
			{ID: 11, RunAttempt: 1, Event: "pull_request", Status: "completed", Conclusion: "failure", HeadSHA: "bbb", HeadBranch: "fix", PR: 3, CreatedAt: created.Add(time.Minute)},
			{ID: 12, RunAttempt: 1, Event: "push", Status: "in_progress", HeadSHA: "ccc", HeadBranch: "dev", CreatedAt: created},
		},
		Artifacts: []githubtest.Artifact{
			{ID: 100, RunID: 10, Name: "9front-riscv64-aaa", Zip: artifactZip(t, map[string][]byte{"riscv64/9bvf": kern})},
			{ID: 101, RunID: 11, Name: "9front-riscv64-bbb", Zip: artifactZip(t, map[string][]byte{"riscv64/9bvf": kern})},
		},
		PRs: []githubtest.PR{{Number: 3, HeadSHA: "bbb", HeadRef: "fix"}},
	}
	srv := httptest.NewServer(gs)
	defer srv.Close()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	gh := &github.Client{BaseURL: srv.URL, Owner: "o", Repo: "r",
		Auth: &github.AppAuth{Issuer: "Iv1", Key: key, Owner: "o", Repo: "r", BaseURL: srv.URL}}
	dir := t.TempDir()
	st, _ := state.Load(filepath.Join(dir, "state.json"))
	b := &fakeBoard{report: passReport(), healthy: true}
	r := &Runner{GH: gh, Board: b, State: st,
		CheckName: "BeagleV-Fire", ArtifactPrefix: "9front-riscv64-", Tarball: "riscv64.tar.gz", Kernel: "riscv64/9bvf",
		Limits:  limitsForTest,
		WorkDir: filepath.Join(dir, "tmp"), LogDir: filepath.Join(dir, "logs"), MaxTries: 2, Now: time.Now}
	p := policy()
	p.Repo = "o/r"
	s := &Service{GH: gh, Runner: r, Policy: p, Workflow: "kernel.yml",
		Interval: time.Minute, BrokenDelay: time.Minute, Keep: 24 * time.Hour}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sleeps := 0
	s.sleep = func(ctx context.Context, d time.Duration) error {
		sleeps++
		gs.Lock()
		defer gs.Unlock()
		switch sleeps {
		case 1:
			// a trusted retest of the pull request, and one from a stranger
			gs.Comments = append(gs.Comments,
				githubtest.Comment{ID: 500, Issue: 3, User: "dev", Association: "MEMBER", Body: "/bvf-lab retest\nplease", At: time.Now().UTC().Add(time.Second)},
				githubtest.Comment{ID: 501, Issue: 3, User: "x", Association: "NONE", Body: "/bvf-lab retest", At: time.Now().UTC().Add(time.Second)})
			b.report.Result = console.Result{Verdict: console.Fail, Stage: console.StageKernel, Reason: `kernel printed "panic: x"`}
		case 3:
			cancel()
		}
		return ctx.Err()
	}
	s.Run(ctx)

	gs.Lock()
	defer gs.Unlock()
	if len(b.jobs) != 3 {
		t.Fatalf("%d boots", len(b.jobs))
	}
	got := map[string]*githubtest.CheckRun{}
	for _, c := range gs.Checks {
		got[c.ExternalID] = c
		if c.Name != "BeagleV-Fire" || c.Status != "completed" || c.StartedAt == "" || c.CompletedAt == "" {
			t.Errorf("%+v", c)
		}
	}
	if len(gs.Checks) != 3 || got["run:10:1"].Conclusion != "success" || got["run:11:1"].Conclusion != "success" ||
		got["retest:500"].Conclusion != "failure" || got["retest:500"].HeadSHA != "bbb" {
		for _, c := range gs.Checks {
			t.Logf("%s %s %s %s", c.ExternalID, c.HeadSHA, c.Status, c.Conclusion)
		}
		t.Fatal("wrong check runs")
	}
	if c := got["run:10:1"]; !strings.Contains(c.Summary, "9front-riscv64-aaa") || !strings.Contains(c.Text, "bootargs is") ||
		!strings.Contains(c.DetailsURL, "/actions/runs/10") {
		t.Errorf("%+v", c)
	}
	if len(gs.Posted) != 1 || gs.Posted[0].Issue != 3 || !strings.Contains(gs.Posted[0].Body, "**fail**") {
		t.Errorf("posted %+v", gs.Posted)
	}
	if strings.Join(gs.Reactions, " ") != "500:eyes" {
		t.Errorf("reactions %q", gs.Reactions)
	}
	for _, q := range gs.Requests {
		if strings.Contains(q, "/blob/") {
			return
		}
	}
	t.Error("artifact not fetched through the redirect")
}
