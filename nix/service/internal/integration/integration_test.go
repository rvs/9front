package integration

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bvflab/internal/board"
	"bvflab/internal/boardexec"
	"bvflab/internal/console"
	"bvflab/internal/controller"
	"bvflab/internal/github"
	"bvflab/internal/githubtest"
	"bvflab/internal/kernelimg"
	"bvflab/internal/state"
)

func kernelBytes(t *testing.T) []byte {
	b, err := os.ReadFile("../kernelimg/testdata/9bvf10.head")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func artifactZip(t *testing.T, files map[string][]byte) []byte {
	z, err := githubtest.ArtifactZip("riscv64.tar.gz", files)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

type fakeBoard struct {
	report  board.Report
	jobs    []board.Job
	healthy bool
}

func (b *fakeBoard) Run(ctx context.Context, j board.Job) (board.Report, error) {
	b.jobs = append(b.jobs, j)
	if j.RawLog != nil {
		j.RawLog.Write([]byte("raw console\r\n"))
	}
	return b.report, nil
}

func (b *fakeBoard) Recover(ctx context.Context) (bool, string) { return b.healthy, "" }

func passReport() board.Report {
	return board.Report{
		Result:   console.Result{Verdict: console.Pass, Stage: console.StageKernel, Reason: `kernel printed "bootargs is"`},
		Lines:    []console.Line{{At: time.Second, Text: "U-Boot 2022.01"}, {At: 20 * time.Second, Text: "bootargs is (tcp, local!device)"}},
		Duration: 20 * time.Second,
		Healthy:  true,
	}
}

// TestServiceAgainstFakeGitHub runs the service with the real client
// against an in-memory GitHub, the board's executor over a fake board,
// and real time.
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
	x := &boardexec.Executor{Board: b, Tarball: "riscv64.tar.gz", Kernel: "riscv64/9bvf",
		Limits: kernelimg.Limits{MaxZip: 1 << 20, MaxTarball: 1 << 20, MaxKernel: 1 << 20, MaxEntries: 100},
		LogDir: filepath.Join(dir, "logs")}
	r := &controller.Runner{GH: gh, Exec: x, State: st,
		CheckName: "BeagleV-Fire", ArtifactPrefix: "9front-riscv64-", MaxArtifact: 1 << 20,
		WorkDir: filepath.Join(dir, "tmp"), MaxTries: 2, Now: time.Now}
	s := &controller.Service{GH: gh, Runner: r, Workflow: "kernel.yml",
		Policy: controller.Policy{Repo: "o/r", AllowForks: true, MaxAge: 72 * time.Hour,
			RetestCommand: "/bvf-lab retest", Trusted: []string{"OWNER", "MEMBER", "COLLABORATOR"}},
		Interval: time.Minute, BrokenDelay: time.Minute, Keep: 24 * time.Hour}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sleeps := 0
	s.Sleep = func(ctx context.Context, d time.Duration) error {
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
	if c := got["run:10:1"]; !strings.Contains(c.Summary, "9front-riscv64-aaa") || !strings.Contains(c.Summary, "| kernel | `riscv64/9bvf` |") ||
		!strings.Contains(c.Text, "bootargs is") || !strings.Contains(c.DetailsURL, "/actions/runs/10") || c.Title != "Booted in 20s" {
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
			goto fetched
		}
	}
	t.Error("artifact not fetched through the redirect")
fetched:
	// What the board got, the executor's records, and what is left over.
	if !strings.HasPrefix(string(b.jobs[0].Kernel), string(kern[:64])) {
		t.Error("the board did not get the kernel of the build")
	}
	for _, f := range []string{"run-10-1.raw", "run-10-1.txt", "run-11-1.raw", "retest-500.txt"} {
		if _, err := os.Stat(filepath.Join(x.LogDir, f)); err != nil {
			t.Error(err)
		}
	}
	if ents, _ := os.ReadDir(r.WorkDir); len(ents) != 0 {
		t.Errorf("left %v", ents)
	}
}

// A build whose kernel is no kernel is the build's failure, found
// by the executor on the artifact the controller handed it.
func TestAKernelThatIsNoKernel(t *testing.T) {
	created := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	gs := &githubtest.Server{Owner: "o", Repo: "r", InstallationID: 42,
		Runs: []githubtest.Run{{ID: 10, RunAttempt: 1, Event: "push", Status: "completed", Conclusion: "success", HeadSHA: "aaa", HeadBranch: "main", CreatedAt: created}},
		Artifacts: []githubtest.Artifact{
			{ID: 100, RunID: 10, Name: "9front-riscv64-aaa", Zip: artifactZip(t, map[string][]byte{"riscv64/9bvf": []byte(strings.Repeat("x", 100))})},
		},
	}
	srv := httptest.NewServer(gs)
	defer srv.Close()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	gh := &github.Client{BaseURL: srv.URL, Owner: "o", Repo: "r",
		Auth: &github.AppAuth{Issuer: "Iv1", Key: key, Owner: "o", Repo: "r", BaseURL: srv.URL}}
	dir := t.TempDir()
	st, _ := state.Load(filepath.Join(dir, "state.json"))
	b := &fakeBoard{report: passReport(), healthy: true}
	x := &boardexec.Executor{Board: b, Tarball: "riscv64.tar.gz", Kernel: "riscv64/9bvf",
		Limits: kernelimg.Limits{MaxZip: 1 << 20, MaxTarball: 1 << 20, MaxKernel: 1 << 20, MaxEntries: 100}, LogDir: filepath.Join(dir, "logs")}
	r := &controller.Runner{GH: gh, Exec: x, State: st, CheckName: "BeagleV-Fire", ArtifactPrefix: "9front-riscv64-",
		MaxArtifact: 1 << 20, WorkDir: filepath.Join(dir, "tmp"), MaxTries: 2, Now: time.Now}
	s := &controller.Service{GH: gh, Runner: r, Workflow: "kernel.yml",
		Policy:   controller.Policy{Repo: "o/r", MaxAge: 72 * time.Hour},
		Interval: time.Minute, BrokenDelay: time.Minute, Keep: 24 * time.Hour}
	ctx := context.Background()
	if err := s.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if ran, err := s.Step(ctx); !ran || err != nil {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
	gs.Lock()
	defer gs.Unlock()
	if len(b.jobs) != 0 || len(gs.Checks) != 1 {
		t.Fatalf("%d boots, %d check runs", len(b.jobs), len(gs.Checks))
	}
	for _, c := range gs.Checks {
		if c.Conclusion != "failure" || c.Title != "Kernel unusable" || !strings.Contains(c.Summary, "RISC-V image header") {
			t.Errorf("%+v", c)
		}
	}
}
