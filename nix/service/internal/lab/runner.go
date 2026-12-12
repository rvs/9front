package lab

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bvflab/internal/board"
	"bvflab/internal/console"
	"bvflab/internal/github"
	"bvflab/internal/kernelimg"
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

type Board interface {
	Run(ctx context.Context, j board.Job) (board.Report, error)
	Recover(ctx context.Context) (bool, string)
}

// Runner tests one job at a time and reports each as a check run.
type Runner struct {
	GH    GitHub
	Board Board
	State *state.State

	CheckName      string
	ArtifactPrefix string
	Tarball        string
	Kernel         string
	Limits         kernelimg.Limits
	WorkDir        string // for downloads
	LogDir         string // console logs, kept
	CommentOnPR    bool   // comment on pull requests whose kernel failed
	MaxTries       int    // attempts when the lab, not the kernel, failed
	Userland       bool   // send the tarball too, to boot on a root built from it and run its tests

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

// Queue announces a new job with a queued check run, unless this app
// already reported on it, as after a lost state file.
func (r *Runner) Queue(ctx context.Context, j *state.Job) error {
	have, err := r.GH.ListCheckRuns(ctx, j.SHA, r.CheckName)
	if err != nil {
		return err
	}
	for _, c := range have {
		if c.ExternalID == j.Key && c.Status == "completed" {
			j.State, j.Reason, j.CheckRunID = state.Skipped, "already reported", c.ID
			return r.State.Save()
		}
	}
	// Only a run with the kernel is announced.
	kern, art, err := r.fetch(ctx, j)
	var missing *missingError
	switch {
	case errors.As(err, &missing):
		return r.skip(ctx, j, missing)
	case err != nil && (ctx.Err() != nil || isGitHub(err)):
		return err
	case err == nil:
		if err := r.cache(j, kern, art); err != nil {
			r.log().Warn("kernel cache", "job", j.Key, "err", err)
		}
	}
	id, err := r.GH.CreateCheckRun(ctx, github.CheckRun{
		Name: r.CheckName, HeadSHA: j.SHA, Status: "queued", ExternalID: j.Key, DetailsURL: j.RunURL,
		Output: &github.CheckOutput{Title: "Waiting for the board", Summary: "Queued for the BeagleV-Fire."},
	})
	if err != nil {
		return err
	}
	j.CheckRunID = id
	if j.Comment != 0 {
		if err := r.GH.AddReaction(ctx, j.Comment, "eyes"); err != nil {
			r.log().Warn("reaction", "job", j.Key, "err", err)
		}
	}
	return r.State.Save()
}

// Answer replies to a retest request that cannot be served.
func (r *Runner) Answer(ctx context.Context, j *state.Job) error {
	if err := r.GH.AddReaction(ctx, j.Comment, "confused"); err != nil {
		r.log().Warn("reaction", "job", j.Key, "err", err)
	}
	_, err := r.GH.CreateIssueComment(ctx, j.PR, fmt.Sprintf("BeagleV-Fire lab: cannot retest: %s.", j.Reason))
	return err
}

// Close completes the check run of a job that will not run.
func (r *Runner) Close(ctx context.Context, j *state.Job) error {
	r.uncache(j)
	if j.CheckRunID == 0 {
		return nil
	}
	return r.complete(ctx, j, "skipped", "Not tested", j.Reason+".", "")
}

func (r *Runner) complete(ctx context.Context, j *state.Job, conclusion, title, summary, text string) error {
	t := r.now()
	c := github.CheckRun{
		Status: "completed", Conclusion: conclusion, CompletedAt: &t, DetailsURL: j.RunURL,
		Output: &github.CheckOutput{Title: title, Summary: summary, Text: text},
	}
	if j.CheckRunID == 0 {
		c.Name, c.HeadSHA, c.ExternalID = r.CheckName, j.SHA, j.Key
		id, err := r.GH.CreateCheckRun(ctx, c)
		j.CheckRunID = id
		return err
	}
	return r.GH.UpdateCheckRun(ctx, j.CheckRunID, c)
}

// Execute tests j.  It reports whether the board is healthy afterwards;
// an error, from GitHub, leaves j pending to be resumed.
func (r *Runner) Execute(ctx context.Context, j *state.Job) (healthy bool, err error) {
	start := r.now()
	j.State, j.Started = state.Running, start
	if err := r.State.Save(); err != nil {
		return true, err
	}
	kern, art, err := r.kernel(ctx, j)
	var missing *missingError
	switch {
	case errors.As(err, &missing) && j.CheckRunID == 0:
		return true, r.skip(ctx, j, missing)
	case errors.As(err, &missing):
		return true, r.finish(ctx, j, missing.conclusion, "", missing.title, missing.Error()+".", "")
	case err != nil && (ctx.Err() != nil || isGitHub(err)):
		return true, err
	}

	run := github.CheckRun{Status: "in_progress", StartedAt: &start, DetailsURL: j.RunURL,
		Output: &github.CheckOutput{Title: "Booting", Summary: "Booting the kernel on the BeagleV-Fire."}}
	if j.CheckRunID == 0 {
		run.Name, run.HeadSHA, run.ExternalID = r.CheckName, j.SHA, j.Key
		if j.CheckRunID, err = r.GH.CreateCheckRun(ctx, run); err != nil {
			return true, err
		}
	} else if uerr := r.GH.UpdateCheckRun(ctx, j.CheckRunID, run); uerr != nil {
		return true, uerr
	}
	if err != nil {
		return true, r.finish(ctx, j, "failure", "fail", "Kernel unusable", fmt.Sprintf("%s from %s: %v.", r.Kernel, art, err), "")
	}

	// Tries counts the boots, not the attempts GitHub spoiled.
	j.Tries++
	if err := r.State.Save(); err != nil {
		return true, err
	}
	rep, err := r.boot(ctx, j, kern)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	sum := sha256.Sum256(kern)
	facts := fmt.Sprintf("| | |\n|-|-|\n| kernel | `%s` from `%s` |\n| sha256 | `%x` |\n| size | %d bytes |\n| run | %s |\n",
		r.Kernel, art, sum, len(kern), j.RunURL)
	switch {
	case err != nil && rep.Verdict == console.Pending:
		rep.Verdict, rep.Reason, rep.Healthy = console.Infra, err.Error(), false
	case err != nil:
		// The kernel's verdict stands; the way back to Linux failed.
		rep.Healthy, rep.Health = false, err.Error()
	}
	if rep.Verdict == console.Infra && j.Tries < r.MaxTries {
		j.State, j.Reason = state.Queued, rep.Reason
		r.log().Warn("lab problem, will retry", "job", j.Key, "reason", rep.Reason)
		uerr := r.GH.UpdateCheckRun(ctx, j.CheckRunID, github.CheckRun{Status: "queued",
			Output: &github.CheckOutput{Title: "Retrying", Summary: "The lab failed (" + rep.Reason + "); trying again."}})
		return rep.Healthy, errors.Join(uerr, r.State.Save())
	}

	var conclusion, title string
	switch rep.Verdict {
	case console.Pass:
		conclusion, title = "success", fmt.Sprintf("Booted in %.0fs", rep.Duration.Seconds())
		if rep.Stage >= console.StageTests {
			title = fmt.Sprintf("Booted and passed the userland tests in %.0fs", rep.Duration.Seconds())
		}
	case console.Fail:
		conclusion, title = "failure", "Failed: "+rep.Reason
	default:
		conclusion, title = "neutral", "Lab problem: "+rep.Reason
	}
	summary := fmt.Sprintf("**%s** at stage *%v* after %.1fs: %s\n\n%s", rep.Verdict, rep.Stage, rep.Duration.Seconds(), rep.Reason, facts)
	if !rep.Healthy {
		summary += fmt.Sprintf("\nThe board did not come back up afterwards: %s\n", rep.Health)
	}
	return rep.Healthy, r.finish(ctx, j, conclusion, string(rep.Verdict), title, summary, consoleText(rep.Lines))
}

func (r *Runner) finish(ctx context.Context, j *state.Job, conclusion, verdict, title, summary, text string) error {
	j.State, j.Verdict, j.Reason, j.Finished = state.Done, verdict, title, r.now()
	if conclusion == "skipped" {
		j.State = state.Skipped
	}
	r.uncache(j)
	if err := r.State.Save(); err != nil {
		return err
	}
	err := r.complete(ctx, j, conclusion, title, summary, text)
	if j.PR != 0 && (j.Comment != 0 || r.CommentOnPR && conclusion == "failure") {
		body := fmt.Sprintf("BeagleV-Fire lab, %.12s: **%s** — %s\n\n%s", j.SHA, conclusionWord(conclusion), title, j.RunURL)
		if _, cerr := r.GH.CreateIssueComment(ctx, j.PR, body); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}
	if err != nil {
		r.log().Error("report", "job", j.Key, "err", err)
	}
	r.log().Info("job done", "job", j.Key, "sha", j.SHA, "conclusion", conclusion, "title", title)
	return nil
}

func conclusionWord(c string) string {
	switch c {
	case "success":
		return "pass"
	case "failure":
		return "fail"
	}
	return c
}

type missingError struct{ conclusion, title, msg string }

func (e *missingError) Error() string { return e.msg }

type githubError struct{ error }

func (e githubError) Unwrap() error { return e.error }

func isGitHub(err error) bool {
	var g githubError
	return errors.As(err, &g)
}

// skip drops a job with nothing to test without a word on GitHub,
// unless someone asked for it.
func (r *Runner) skip(ctx context.Context, j *state.Job, m *missingError) error {
	j.State, j.Reason, j.Finished = state.Skipped, m.Error(), r.now()
	r.uncache(j)
	r.log().Info("nothing to test", "job", j.Key, "sha", j.SHA, "reason", m.Error())
	if err := r.State.Save(); err != nil {
		return err
	}
	if j.Comment != 0 {
		return r.Answer(ctx, j)
	}
	return nil
}

func (r *Runner) cachePath(j *state.Job) string {
	return filepath.Join(r.WorkDir, "kernel-"+strings.ReplaceAll(j.Key, ":", "-"))
}

func (r *Runner) userlandPath(j *state.Job) string {
	return filepath.Join(r.WorkDir, "userland-"+strings.ReplaceAll(j.Key, ":", "-"))
}

func (r *Runner) cache(j *state.Job, kern []byte, art string) error {
	if err := os.MkdirAll(r.WorkDir, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(r.cachePath(j), kern, 0600); err != nil {
		return err
	}
	j.Artifact = art
	return nil
}

func (r *Runner) uncache(j *state.Job) {
	os.Remove(r.cachePath(j))
	os.Remove(r.userlandPath(j))
	j.Artifact = ""
}

// kernel returns the job's kernel, cached when it was queued or fetched.
func (r *Runner) kernel(ctx context.Context, j *state.Job) ([]byte, string, error) {
	if _, err := os.Stat(r.userlandPath(j)); j.Artifact != "" && (!r.Userland || err == nil) {
		if k, err := os.ReadFile(r.cachePath(j)); err == nil && kernelimg.Validate(k) == nil {
			return k, j.Artifact, nil
		}
	}
	return r.fetch(ctx, j)
}

// Sweep removes cached kernels of jobs no longer pending.
func (r *Runner) Sweep() {
	keep := map[string]bool{}
	for _, j := range r.State.Pending() {
		keep[filepath.Base(r.cachePath(j))] = true
		keep[filepath.Base(r.userlandPath(j))] = true
	}
	ents, _ := os.ReadDir(r.WorkDir)
	for _, e := range ents {
		if (strings.HasPrefix(e.Name(), "kernel-") || strings.HasPrefix(e.Name(), "userland-")) && !keep[e.Name()] {
			os.Remove(filepath.Join(r.WorkDir, e.Name()))
		}
	}
}

// fetch downloads the run's artifact and extracts the kernel.
func (r *Runner) fetch(ctx context.Context, j *state.Job) ([]byte, string, error) {
	arts, err := r.GH.ListArtifacts(ctx, j.RunID)
	if err != nil {
		return nil, "", githubError{err}
	}
	var art *github.Artifact
	for i := range arts {
		a := &arts[i]
		if strings.HasPrefix(a.Name, r.ArtifactPrefix) && !a.Expired && (art == nil || a.CreatedAt.After(art.CreatedAt)) {
			art = a
		}
	}
	if art == nil {
		return nil, "", &missingError{"skipped", "No riscv64 build", fmt.Sprintf("run %d has no unexpired %s* artifact", j.RunID, r.ArtifactPrefix)}
	}
	if err := os.MkdirAll(r.WorkDir, 0700); err != nil {
		return nil, art.Name, err
	}
	f, err := os.CreateTemp(r.WorkDir, "artifact-*.zip")
	if err != nil {
		return nil, art.Name, err
	}
	defer os.Remove(f.Name())
	_, err = r.GH.DownloadArtifact(ctx, art.ID, f, r.Limits.MaxZip)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, art.Name, githubError{fmt.Errorf("download %s: %w", art.Name, err)}
	}
	kern, err := kernelimg.Extract(f.Name(), r.Tarball, r.Kernel, r.Limits)
	if errors.Is(err, kernelimg.ErrNoKernel) {
		return nil, art.Name, &missingError{"neutral", "No " + r.Kernel + " in the build", fmt.Sprintf("%s has no %s in %s", art.Name, r.Kernel, r.Tarball)}
	}
	if err != nil {
		return nil, art.Name, err
	}
	if err := kernelimg.Validate(kern); err != nil {
		return nil, art.Name, err
	}
	if r.Userland {
		if err := r.keepUserland(j, f.Name()); err != nil {
			return nil, art.Name, fmt.Errorf("keep the userland: %w", err)
		}
	}
	return kern, art.Name, nil
}

// keepUserland copies the artifact's tarball to the job's userland path.
func (r *Runner) keepUserland(j *state.Job, zip string) error {
	f, err := os.CreateTemp(r.WorkDir, "userland-*.new")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = kernelimg.Tarball(zip, r.Tarball, f, r.Limits)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), r.userlandPath(j))
}

func (r *Runner) boot(ctx context.Context, j *state.Job, kern []byte) (board.Report, error) {
	if err := os.MkdirAll(r.LogDir, 0750); err != nil {
		return board.Report{}, err
	}
	base := filepath.Join(r.LogDir, strings.ReplaceAll(j.Key, ":", "-"))
	raw, err := os.Create(base + ".raw")
	if err != nil {
		return board.Report{}, err
	}
	defer raw.Close()
	var b [8]byte
	rand.Read(b[:])
	bj := board.Job{Nonce: hex.EncodeToString(b[:]), Kernel: kern, RawLog: raw}
	if r.Userland {
		if bj.Userland, err = os.ReadFile(r.userlandPath(j)); err != nil {
			return board.Report{}, err
		}
		bj.SHA = j.SHA
	}
	rep, err := r.Board.Run(ctx, bj)
	var txt strings.Builder
	for _, l := range rep.Lines {
		fmt.Fprintf(&txt, "%9.3f %s\n", l.At.Seconds(), l.Text)
	}
	fmt.Fprintf(&txt, "verdict: %s (stage %v) after %v: %s\n", rep.Verdict, rep.Stage, rep.Duration, rep.Reason)
	if err != nil {
		fmt.Fprintf(&txt, "error: %v\n", err)
	}
	if werr := os.WriteFile(base+".txt", []byte(txt.String()), 0640); werr != nil {
		r.log().Warn("log", "err", werr)
	}
	return rep, err
}

// consoleText is the check run's text: the end of the console in a
// code block, within GitHub's limit.
func consoleText(lines []console.Line) string {
	const limit = github.MaxOutputBytes - 200
	var out []string
	n := 0
	for i := len(lines) - 1; i >= 0; i-- {
		l := fmt.Sprintf("%8.3f %s\n", lines[i].At.Seconds(), strings.ReplaceAll(lines[i].Text, "```", "`\u200b``"))
		if n+len(l) > limit {
			break
		}
		out = append(out, l)
		n += len(l)
	}
	var b strings.Builder
	if len(out) < len(lines) {
		fmt.Fprintf(&b, "(%d earlier lines are in the lab's log)\n", len(lines)-len(out))
	}
	b.WriteString("```\n")
	for i := len(out) - 1; i >= 0; i-- {
		b.WriteString(out[i])
	}
	b.WriteString("```\n")
	return b.String()
}
