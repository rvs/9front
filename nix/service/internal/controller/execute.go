package controller

import (
	"context"
	"errors"

	"bvflab/internal/executor"
	"bvflab/internal/github"
	"bvflab/internal/state"
)

// Execute tests j.  It reports whether the test bed is healthy
// afterwards; an error, from GitHub, leaves j pending to be resumed.
func (r *Runner) Execute(ctx context.Context, j *state.Job) (healthy bool, err error) {
	start := r.now()
	j.State, j.Started = state.Running, start
	if err := r.State.Save(); err != nil {
		return true, err
	}
	r.emit(EvStarted, j, "tries", j.Tries)
	art, subj, err := r.inspect(ctx, j)
	var missing *missingError
	switch {
	case errors.As(err, &missing) && j.CheckRunID == 0:
		return true, r.skip(ctx, j, missing)
	case errors.As(err, &missing):
		return true, r.finish(ctx, j, nothing(missing))
	case err != nil && (ctx.Err() != nil || isGitHub(err)):
		return true, err
	}

	run := github.CheckRun{Status: "in_progress", StartedAt: &start, DetailsURL: j.RunURL, Output: r.testing()}
	if j.CheckRunID == 0 {
		run.Name, run.HeadSHA, run.ExternalID = r.CheckName, j.SHA, j.Key
		if j.CheckRunID, err = r.GH.CreateCheckRun(ctx, run); err != nil {
			return true, err
		}
	} else if uerr := r.GH.UpdateCheckRun(ctx, j.CheckRunID, run); uerr != nil {
		return true, uerr
	}
	// What cannot be tested is the build's failure, which says nothing
	// of the lab, so it does not count as a try.
	if ref := executor.Refused(err); ref != nil {
		return true, r.finish(ctx, j, unusable(ref))
	}

	// Tries counts the tests, not the attempts GitHub spoiled.
	j.Tries++
	if err := r.State.Save(); err != nil {
		return true, err
	}
	var rep executor.Report
	if err != nil {
		// The artifact could not be read: the lab's trouble, and the
		// test bed was not used.
		rep = executor.Report{Verdict: executor.Infra, Reason: err.Error(), Healthy: true}
	} else {
		rep, err = r.Exec.Run(ctx, executor.Request{Job: j.Key, Artifact: art})
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		rep = checked(rep, err)
	}

	if rep.Verdict == executor.Infra && j.Tries < r.MaxTries {
		j.State, j.Reason = state.Queued, rep.Reason
		r.emit(EvRetry, j, "tries", j.Tries, "reason", rep.Reason)
		uerr := r.GH.UpdateCheckRun(ctx, j.CheckRunID, github.CheckRun{Status: "queued", Output: retrying(rep.Reason)})
		return rep.Healthy, errors.Join(uerr, r.State.Save())
	}
	return rep.Healthy, r.finish(ctx, j, r.reported(j.RunURL, art, subj, rep))
}

// checked is the executor's report, or if it breaks the contract (an
// error other than the end of its context, a report that does not
// validate) a failure of the lab, with the test bed in doubt.
func checked(rep executor.Report, err error) executor.Report {
	if err != nil {
		err = errors.New("executor: " + err.Error())
	} else if err = rep.Validate(); err != nil {
		err = errors.New("executor report: " + err.Error())
	}
	if err != nil {
		return executor.Report{Verdict: executor.Infra, Reason: err.Error(), Health: err.Error()}
	}
	return rep
}
