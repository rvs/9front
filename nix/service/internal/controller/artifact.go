package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"bvflab/internal/executor"
	"bvflab/internal/github"
	"bvflab/internal/state"
)

// A missingError is a run with nothing to test, which is no one's
// failure: a run without a build, or a build without what the executor
// tests.
type missingError struct{ conclusion, title, msg string }

func (e *missingError) Error() string { return e.msg }

type githubError struct{ error }

func (e githubError) Unwrap() error { return e.error }

func isGitHub(err error) bool {
	var g githubError
	return errors.As(err, &g)
}

// The controller keeps the artifact of each job that is not over in
// WorkDir, so that an artifact that GitHub has let expire since the job
// was announced can still be tested, and so that it is downloaded once.
func (r *Runner) artifactPath(j *state.Job) string {
	return filepath.Join(r.WorkDir, "artifact-"+strings.ReplaceAll(j.Key, ":", "-")+".zip")
}

// drop forgets the job's artifact.
func (r *Runner) drop(j *state.Job) {
	os.Remove(r.artifactPath(j))
	j.Artifact = ""
}

// artifact is the job's artifact: the one kept, or the run's newest
// unexpired one with the prefix, downloaded.
func (r *Runner) artifact(ctx context.Context, j *state.Job) (executor.Artifact, error) {
	if _, err := os.Stat(r.artifactPath(j)); err == nil && j.Artifact != "" {
		return executor.Artifact{Name: j.Artifact, Path: r.artifactPath(j)}, nil
	}
	arts, err := r.GH.ListArtifacts(ctx, j.RunID)
	if err != nil {
		return executor.Artifact{}, githubError{err}
	}
	var art *github.Artifact
	for i := range arts {
		a := &arts[i]
		if strings.HasPrefix(a.Name, r.ArtifactPrefix) && !a.Expired && (art == nil || a.CreatedAt.After(art.CreatedAt)) {
			art = a
		}
	}
	if art == nil {
		return executor.Artifact{}, &missingError{"skipped", "No riscv64 build", fmt.Sprintf("run %d has no unexpired %s* artifact", j.RunID, r.ArtifactPrefix)}
	}
	if err := os.MkdirAll(r.WorkDir, 0700); err != nil {
		return executor.Artifact{}, err
	}
	f, err := os.CreateTemp(r.WorkDir, "artifact-*.part")
	if err != nil {
		return executor.Artifact{}, err
	}
	defer os.Remove(f.Name())
	_, err = r.GH.DownloadArtifact(ctx, art.ID, f, r.MaxArtifact)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return executor.Artifact{}, githubError{fmt.Errorf("download %s: %w", art.Name, err)}
	}
	if err := os.Rename(f.Name(), r.artifactPath(j)); err != nil {
		return executor.Artifact{}, err
	}
	j.Artifact = art.Name
	return executor.Artifact{Name: art.Name, Path: r.artifactPath(j)}, nil
}

// inspect has the executor look at the job's artifact.  The errors are
// a *missingError for a job with nothing to test; a *executor.Refusal
// for an artifact that cannot be tested; those of GitHub, which a later
// attempt may not have; and the lab's own.
func (r *Runner) inspect(ctx context.Context, j *state.Job) (executor.Artifact, executor.Subject, error) {
	art, err := r.artifact(ctx, j)
	if err != nil {
		return art, executor.Subject{}, err
	}
	s, err := r.Exec.Inspect(ctx, art)
	if ref := executor.Refused(err); ref != nil && ref.Kind == executor.NothingToTest {
		err = &missingError{"neutral", ref.Title, ref.Detail}
	}
	return art, s, err
}

// Sweep removes the artifacts of jobs no longer pending, and what an
// earlier version kept instead.
func (r *Runner) Sweep() {
	keep := map[string]bool{}
	for _, j := range r.State.Pending() {
		keep[filepath.Base(r.artifactPath(j))] = true
	}
	ents, _ := os.ReadDir(r.WorkDir)
	for _, e := range ents {
		n := e.Name()
		if (strings.HasPrefix(n, "artifact-") || strings.HasPrefix(n, "kernel-") || strings.HasPrefix(n, "userland-")) && !keep[n] {
			os.Remove(filepath.Join(r.WorkDir, n))
		}
	}
}
