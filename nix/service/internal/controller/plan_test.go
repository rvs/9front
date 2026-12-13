package controller

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bvflab/internal/github"
	"bvflab/internal/state"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func policy() Policy {
	return Policy{
		Repo:          "aifoundry-org/9front",
		AllowForks:    true,
		MaxAge:        72 * time.Hour,
		RetestCommand: "/bvf-lab retest",
		Trusted:       []string{"OWNER", "MEMBER", "COLLABORATOR"},
	}
}

func emptyState(t *testing.T) *state.State {
	s, err := state.Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func push(id int64, sha, branch string, age time.Duration) github.Run {
	return github.Run{ID: id, RunAttempt: 1, Event: "push", Status: "completed", Conclusion: "success",
		HeadSHA: sha, HeadBranch: branch, HeadRepo: "aifoundry-org/9front", Repo: "aifoundry-org/9front",
		CreatedAt: now.Add(-age), HTMLURL: "https://github.com/run/" + sha}
}

func pr(id int64, sha string, num int, fork bool, age time.Duration) github.Run {
	r := push(id, sha, "feature", age)
	r.Event = "pull_request"
	if fork {
		r.HeadRepo = "rvs/9front"
	} else {
		r.PullRequests = []github.RunPR{{Number: num, HeadSHA: sha}}
	}
	return r
}

func keys(js []*state.Job) string {
	var k []string
	for _, j := range js {
		k = append(k, j.Key)
	}
	return strings.Join(k, " ")
}

func TestPlanAcceptsCompletedRuns(t *testing.T) {
	st := emptyState(t)
	runs := []github.Run{push(1, "a1", "main", time.Hour), pr(2, "b2", 5, false, 2*time.Hour)}
	got := Plan(runs, nil, nil, st, policy(), now)
	if keys(got.New) != "run:2:1 run:1:1" {
		t.Fatalf("new: %s", keys(got.New))
	}
	j := got.New[1]
	if j.SHA != "a1" || j.Branch != "main" || j.Event != "push" || j.Group != "push:aifoundry-org/9front:main" ||
		j.State != state.Queued || j.RunURL == "" || !j.Created.Equal(now.Add(-time.Hour)) {
		t.Errorf("%+v", j)
	}
	if got.New[0].PR != 5 || got.New[0].Group != "pr:5" {
		t.Errorf("%+v", got.New[0])
	}
}

func TestPlanSkipsWhatItShould(t *testing.T) {
	st := emptyState(t)
	st.Put(&state.Job{Key: "run:9:1", State: state.Done})
	old := push(3, "c3", "main", 73*time.Hour)
	running := push(4, "d4", "main", time.Hour)
	running.Status, running.Conclusion = "in_progress", ""
	cancelled := push(5, "e5", "main", time.Hour)
	cancelled.Conclusion = "cancelled"
	other := push(6, "f6", "main", time.Hour)
	other.Repo = "someone/else"
	sched := push(7, "g7", "main", time.Hour)
	sched.Event = "schedule"
	done := push(9, "h9", "x", time.Hour)
	failed := push(10, "i10", "y", time.Hour)
	failed.Conclusion = "failure" // another arch or the QEMU smoke test may have failed
	got := Plan([]github.Run{old, running, cancelled, other, sched, done, failed}, nil, nil, st, policy(), now)
	if keys(got.New) != "run:10:1" {
		t.Fatalf("new: %s", keys(got.New))
	}
}

func TestPlanForks(t *testing.T) {
	runs := []github.Run{pr(1, "a1", 0, true, time.Hour)}
	prs := []github.PullRequest{{Number: 12, HeadSHA: "a1", HeadRepo: "rvs/9front"}}
	got := Plan(runs, prs, nil, emptyState(t), policy(), now)
	if len(got.New) != 1 || got.New[0].PR != 12 || got.New[0].HeadRepo != "rvs/9front" || got.New[0].Group != "pr:12" {
		t.Fatalf("%+v", got.New)
	}
	p := policy()
	p.AllowForks = false
	if got := Plan(runs, prs, nil, emptyState(t), p, now); len(got.New) != 0 {
		t.Fatalf("fork accepted: %s", keys(got.New))
	}
}

func TestPlanTestsACommitOncePreferringThePullRequestRun(t *testing.T) {
	st := emptyState(t)
	runs := []github.Run{push(1, "a1", "feature", time.Hour), pr(2, "a1", 5, false, time.Hour)}
	got := Plan(runs, nil, nil, st, policy(), now)
	if keys(got.New) != "run:2:1" {
		t.Fatalf("new: %s", keys(got.New))
	}
	for _, j := range got.New {
		st.Put(j)
	}
	// the push run is not picked up later either
	if got := Plan(runs, nil, nil, st, policy(), now); len(got.New) != 0 {
		t.Fatalf("again: %s", keys(got.New))
	}
}

func TestPlanRerunAttemptIsANewJob(t *testing.T) {
	st := emptyState(t)
	r := push(1, "a1", "main", time.Hour)
	st.Put(&state.Job{Key: "run:1:1", SHA: "a1", State: state.Done})
	r.RunAttempt = 2
	if got := Plan([]github.Run{r}, nil, nil, st, policy(), now); keys(got.New) != "run:1:2" {
		t.Fatalf("new: %s", keys(got.New))
	}
}

func TestSupersede(t *testing.T) {
	st := emptyState(t)
	st.Put(&state.Job{Key: "run:1:1", Group: "pr:5", State: state.Queued, Created: now.Add(-3 * time.Hour)})
	st.Put(&state.Job{Key: "run:2:1", Group: "pr:5", State: state.Running, Created: now.Add(-4 * time.Hour)})
	st.Put(&state.Job{Key: "run:3:1", Group: "pr:5", State: state.Queued, Created: now.Add(-time.Hour)})
	st.Put(&state.Job{Key: "run:4:1", Group: "push:main", State: state.Queued, Created: now.Add(-5 * time.Hour)})
	st.Put(&state.Job{Key: "run:5:1", Group: "push:main", State: state.Done, Created: now})
	got := Supersede(st)
	if keys(got) != "run:1:1" {
		t.Fatalf("superseded: %s", keys(got))
	}
	j := st.Get("run:1:1")
	if j.State != state.Superseded || !strings.Contains(j.Reason, "run:3:1") {
		t.Errorf("%+v", j)
	}
	if st.Get("run:2:1").State != state.Running || st.Get("run:4:1").State != state.Queued {
		t.Error("touched the running job or a lone queued one")
	}
}

func comment(id int64, issue int, body, assoc string) github.Comment {
	return github.Comment{ID: id, Issue: issue, Body: body, AuthorAssociation: assoc, User: "u", UpdatedAt: now}
}

func TestRetest(t *testing.T) {
	st := emptyState(t)
	st.Put(&state.Job{Key: "run:2:1", SHA: "b2", State: state.Done})
	runs := []github.Run{pr(2, "b2", 5, false, time.Hour)}
	prs := []github.PullRequest{{Number: 5, HeadSHA: "b2"}, {Number: 6, HeadSHA: "zz"}}
	cs := []github.Comment{
		comment(100, 5, "/bvf-lab retest", "MEMBER"),
		comment(101, 5, "/bvf-lab retest", "NONE"),
		comment(102, 5, "please /bvf-lab retest", "OWNER"),
		comment(103, 6, "/bvf-lab retest\nthanks", "OWNER"),
		comment(104, 7, "/bvf-lab retest", "OWNER"),
	}
	got := Plan(runs, prs, cs, st, policy(), now)
	if keys(got.New) != "retest:100" {
		t.Fatalf("new: %s", keys(got.New))
	}
	j := got.New[0]
	if j.RunID != 2 || j.SHA != "b2" || j.PR != 5 || j.Group != "pr:5" || j.Comment != 100 || j.State != state.Queued {
		t.Errorf("%+v", j)
	}
	// 101 untrusted: ignored quietly; 103 no run for the PR's head; 104 not an open PR
	if keys(got.Rejected) != "retest:103 retest:104" {
		t.Errorf("rejected: %s", keys(got.Rejected))
	}
	for _, r := range got.Rejected {
		if r.State != state.Skipped || r.Reason == "" || r.Comment == 0 {
			t.Errorf("%+v", r)
		}
	}
	if !got.CommentsSince.Equal(now) {
		t.Errorf("comments since %v", got.CommentsSince)
	}
	// handled comments are not handled again
	for _, j := range append(got.New, got.Rejected...) {
		st.Put(j)
	}
	if got := Plan(runs, prs, cs, st, policy(), now); len(got.New)+len(got.Rejected) != 0 {
		t.Fatalf("again: %s %s", keys(got.New), keys(got.Rejected))
	}
}
