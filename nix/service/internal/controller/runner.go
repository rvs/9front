package controller

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"bvflab/internal/executor"
	"bvflab/internal/github"
	"bvflab/internal/state"
)

// GitHub is what the runner needs of the API.
type GitHub interface {
	ListArtifacts(ctx context.Context, runID int64) ([]github.Artifact, error)
	DownloadArtifact(ctx context.Context, id int64, w io.Writer, max int64) (int64, error)
	CreateCheckRun(ctx context.Context, c github.CheckRun) (int64, error)
	UpdateCheckRun(ctx context.Context, id int64, c github.CheckRun) error
	ListCheckRuns(ctx context.Context, sha, name string) ([]github.CheckRunInfo, error)
	CreateIssueComment(ctx context.Context, issue int, body string) (int64, error)
	AddReaction(ctx context.Context, commentID int64, content string) error
}

// Runner tests one job at a time, by its executor, and reports each as a
// check run.  It knows what GitHub knows of a job and nothing of how the
// executor tests it: see package executor.
type Runner struct {
	GH    GitHub
	Exec  executor.Executor
	State *state.State

	CheckName      string // of the check runs, and the test bed in what is said of them
	ArtifactPrefix string // of the artifact to test, as the build names it
	MaxArtifact    int64  // the most to download of one
	WorkDir        string // for the artifacts of the jobs that are not over
	CommentOnPR    bool   // comment on pull requests whose test failed
	MaxTries       int    // tests, when the lab, not what was tested, failed

	Now func() time.Time
	Log *slog.Logger
}

func (r *Runner) now() time.Time { return r.Now().UTC().Truncate(time.Second) }

func (r *Runner) log() *slog.Logger {
	if r.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return r.Log
}

// emit logs an event, of the job j if there is one.
func (r *Runner) emit(ev Event, j *state.Job, attrs ...any) {
	if j != nil {
		attrs = append([]any{"job", j.Key, "state", string(j.State)}, attrs...)
	}
	r.log().Log(context.Background(), ev.level(), string(ev), attrs...)
}

// Queue announces a new job with a queued check run, unless this app
// already reported on it, as after a lost state file, or there is
// nothing to test.
func (r *Runner) Queue(ctx context.Context, j *state.Job) error {
	have, err := r.GH.ListCheckRuns(ctx, j.SHA, r.CheckName)
	if err != nil {
		return err
	}
	for _, c := range have {
		if c.ExternalID == j.Key && c.Status == "completed" {
			j.State, j.Reason, j.CheckRunID = state.Skipped, "already reported", c.ID
			r.emit(EvKnown, j, "check_run", c.ID)
			return r.State.Save()
		}
	}
	// Only a run with something to test is announced.  What cannot be
	// tested is announced too, and reported when its turn comes.
	_, _, err = r.inspect(ctx, j)
	var missing *missingError
	switch {
	case errors.As(err, &missing):
		return r.skip(ctx, j, missing)
	case err != nil && (ctx.Err() != nil || isGitHub(err)):
		return err
	}
	id, err := r.GH.CreateCheckRun(ctx, github.CheckRun{
		Name: r.CheckName, HeadSHA: j.SHA, Status: "queued", ExternalID: j.Key, DetailsURL: j.RunURL,
		Output: r.waiting(),
	})
	if err != nil {
		return err
	}
	j.CheckRunID = id
	if j.Comment != 0 {
		r.react(ctx, j, reactSeen)
	}
	r.emit(EvAnnounced, j, "check_run", id)
	return r.State.Save()
}

// react puts a reaction on the retest request of j.  It is a courtesy:
// when it fails, the job goes on.
func (r *Runner) react(ctx context.Context, j *state.Job, content string) {
	if err := r.GH.AddReaction(ctx, j.Comment, content); err != nil {
		r.emit(EvReactionFailed, j, "content", content, "err", err)
	}
}

// Answer replies to a retest request that cannot be served.
func (r *Runner) Answer(ctx context.Context, j *state.Job) error {
	r.react(ctx, j, reactRefused)
	_, err := r.GH.CreateIssueComment(ctx, j.PR, r.cannotRetest(j.Reason))
	return err
}

// Close completes the check run of a job that will not run, because
// another has come after it.
func (r *Runner) Close(ctx context.Context, j *state.Job) error {
	r.drop(j)
	r.emit(EvSuperseded, j, "reason", j.Reason)
	if j.CheckRunID == 0 {
		return nil
	}
	return r.complete(ctx, j, notTested(j.Reason))
}

// complete tells GitHub how a job ended: on its check run, which it
// creates if the job has none.
func (r *Runner) complete(ctx context.Context, j *state.Job, o outcome) error {
	t := r.now()
	c := github.CheckRun{
		Status: "completed", Conclusion: o.conclusion, CompletedAt: &t, DetailsURL: j.RunURL,
		Output: &github.CheckOutput{Title: o.title, Summary: o.summary, Text: o.text},
	}
	if j.CheckRunID == 0 {
		c.Name, c.HeadSHA, c.ExternalID = r.CheckName, j.SHA, j.Key
		id, err := r.GH.CreateCheckRun(ctx, c)
		j.CheckRunID = id
		return err
	}
	return r.GH.UpdateCheckRun(ctx, j.CheckRunID, c)
}

// skip drops a job with nothing to test without a word on GitHub,
// unless someone asked for it.
func (r *Runner) skip(ctx context.Context, j *state.Job, m *missingError) error {
	j.State, j.Reason, j.Finished = state.Skipped, m.Error(), r.now()
	r.drop(j)
	r.emit(EvSkipped, j, "reason", m.Error())
	if err := r.State.Save(); err != nil {
		return err
	}
	if j.Comment != 0 {
		return r.Answer(ctx, j)
	}
	return nil
}

// finish ends j with its outcome: the state first, then GitHub.  A
// failure to tell GitHub is not the job's: it is logged, and the job
// stays done.
func (r *Runner) finish(ctx context.Context, j *state.Job, o outcome) error {
	j.State, j.Verdict, j.Reason, j.Finished = state.Done, o.verdict, o.title, r.now()
	if o.conclusion == "skipped" {
		j.State = state.Skipped
	}
	r.drop(j)
	if err := r.State.Save(); err != nil {
		return err
	}
	r.emit(EvFinished, j, "conclusion", o.conclusion, "title", o.title)
	err := r.complete(ctx, j, o)
	if j.PR != 0 && (j.Comment != 0 || r.CommentOnPR && o.conclusion == "failure") {
		if _, cerr := r.GH.CreateIssueComment(ctx, j.PR, r.verdictComment(j.SHA, j.RunURL, o)); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}
	if err != nil {
		r.emit(EvUnreported, j, "err", err)
	}
	return nil
}
