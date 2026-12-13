// Package controller decides what to test, tests it and reports to GitHub.
package controller

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"bvflab/internal/github"
	"bvflab/internal/state"
)

type Policy struct {
	Repo          string // owner/name; runs of other repositories are ignored
	AllowForks    bool
	MaxAge        time.Duration
	RetestCommand string
	Trusted       []string // author associations that may ask for a retest
}

type Planned struct {
	New           []*state.Job // to queue, oldest first
	Rejected      []*state.Job // retest requests that cannot be served, to answer
	CommentsSince time.Time    // where the next comment listing may start
}

// triggers are the workflow events whose runs are tested.
var triggers = map[string]bool{"push": true, "pull_request": true, "workflow_dispatch": true}

// Plan turns completed workflow runs and retest comments into jobs.
// It does not change st.
func Plan(runs []github.Run, prs []github.PullRequest, comments []github.Comment,
	st *state.State, p Policy, now time.Time) Planned {
	var out Planned
	out.CommentsSince = st.CommentsSince

	tested := map[string]bool{} // commits with a job from some run
	for _, j := range st.Jobs {
		if j.RunID != 0 && j.Comment == 0 {
			tested[j.SHA+" "+fmt.Sprint(j.RunID)] = true
			tested[j.SHA] = true
		}
	}
	// Pull request runs first: of a push and a pull request run of the
	// same commit, test the merge the pull request run built.
	cand := slices.Clone(runs)
	sort.SliceStable(cand, func(a, b int) bool {
		pa, pb := cand[a].Event == "pull_request", cand[b].Event == "pull_request"
		if pa != pb {
			return pa
		}
		return cand[a].ID < cand[b].ID
	})
	for _, r := range cand {
		if !p.usable(r, now) || st.Get(runKey(r)) != nil {
			continue
		}
		// another attempt of a run already tested is an explicit rerun
		if tested[r.HeadSHA] && !tested[r.HeadSHA+" "+fmt.Sprint(r.ID)] {
			continue
		}
		tested[r.HeadSHA] = true
		tested[r.HeadSHA+" "+fmt.Sprint(r.ID)] = true
		j := jobFor(r, prs)
		j.Key = runKey(r)
		out.New = append(out.New, j)
	}

	for _, c := range comments {
		if c.UpdatedAt.After(out.CommentsSince) {
			out.CommentsSince = c.UpdatedAt
		}
		if !p.isRetest(c) {
			continue
		}
		key := fmt.Sprintf("retest:%d", c.ID)
		if st.Get(key) != nil {
			continue
		}
		reject := func(format string, args ...any) {
			out.Rejected = append(out.Rejected, &state.Job{Key: key, Comment: c.ID, PR: c.Issue,
				State: state.Skipped, Reason: fmt.Sprintf(format, args...), Created: c.CreatedAt, Finished: now})
		}
		i := slices.IndexFunc(prs, func(pr github.PullRequest) bool { return pr.Number == c.Issue })
		if i < 0 {
			reject("#%d is not an open pull request", c.Issue)
			continue
		}
		var best *github.Run
		for k := range runs {
			r := &runs[k]
			if r.HeadSHA == prs[i].HeadSHA && p.usable(*r, now) && (best == nil || r.CreatedAt.After(best.CreatedAt)) {
				best = r
			}
		}
		if best == nil {
			reject("no completed %s run of %.12s from the last %v to test", "kernel build", prs[i].HeadSHA, p.MaxAge)
			continue
		}
		j := jobFor(*best, prs)
		j.Key, j.Comment, j.PR, j.Group = key, c.ID, c.Issue, fmt.Sprintf("pr:%d", c.Issue)
		j.Created = c.CreatedAt
		out.New = append(out.New, j)
	}
	sort.SliceStable(out.New, func(a, b int) bool { return out.New[a].Created.Before(out.New[b].Created) })
	return out
}

func (p Policy) usable(r github.Run, now time.Time) bool {
	switch {
	case r.Status != "completed", r.Conclusion != "success" && r.Conclusion != "failure":
		return false
	case !triggers[r.Event], r.Repo != p.Repo, now.Sub(r.CreatedAt) > p.MaxAge:
		return false
	case r.HeadRepo != p.Repo && !p.AllowForks:
		return false
	}
	return true
}

func (p Policy) isRetest(c github.Comment) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(c.Body), "\n")
	return c.Issue != 0 && p.RetestCommand != "" &&
		strings.TrimSpace(first) == p.RetestCommand && slices.Contains(p.Trusted, c.AuthorAssociation)
}

func runKey(r github.Run) string { return fmt.Sprintf("run:%d:%d", r.ID, r.RunAttempt) }

func jobFor(r github.Run, prs []github.PullRequest) *state.Job {
	j := &state.Job{RunID: r.ID, Attempt: r.RunAttempt, SHA: r.HeadSHA, Branch: r.HeadBranch,
		HeadRepo: r.HeadRepo, Event: r.Event, RunURL: r.HTMLURL, Created: r.CreatedAt, State: state.Queued}
	if r.Event == "pull_request" {
		if len(r.PullRequests) > 0 {
			j.PR = r.PullRequests[0].Number
		} else {
			// runs of fork pull requests do not name them
			for _, pr := range prs {
				if pr.HeadSHA == r.HeadSHA && pr.HeadRepo == r.HeadRepo {
					j.PR = pr.Number
				}
			}
		}
	}
	if j.PR != 0 {
		j.Group = fmt.Sprintf("pr:%d", j.PR)
	} else {
		j.Group = fmt.Sprintf("%s:%s:%s", r.Event, r.HeadRepo, r.HeadBranch)
	}
	return j
}

// Supersede marks queued jobs that have a newer queued job in their
// group as superseded and returns them.  Running jobs are left alone.
func Supersede(st *state.State) []*state.Job {
	newest := map[string]*state.Job{}
	for _, j := range st.Jobs {
		if j.State != state.Queued {
			continue
		}
		if n := newest[j.Group]; n == nil || j.Created.After(n.Created) || j.Created.Equal(n.Created) && j.Key > n.Key {
			newest[j.Group] = j
		}
	}
	var out []*state.Job
	for _, j := range st.Jobs {
		if n := newest[j.Group]; j.State == state.Queued && n != j {
			j.State = state.Superseded
			j.Reason = "superseded by " + n.Key
			out = append(out, j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Key < out[b].Key })
	return out
}
