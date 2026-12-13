// Package boardexec is the executor.Executor that boots a build's
// kernel on the BeagleV-Fire, through the board in this host or through
// an agent.
//
// It reads the artifact under limits (internal/kernelimg), checks that
// the kernel is an image, gives the job a nonce that the console echoes,
// sends the kernel (and, for userland tests, the root's tarball) to
// the board, keeps the console of every job in LogDir and turns the
// board's report into the contract's.
package boardexec

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"bvflab/internal/board"
	"bvflab/internal/console"
	"bvflab/internal/executor"
	"bvflab/internal/kernelimg"
)

// A Board runs a job on the board: *board.Board, in the host the board
// is wired to, or *agent.Client, which asks the agent that is.
type Board interface {
	Run(ctx context.Context, j board.Job) (board.Report, error)
	Recover(ctx context.Context) (bool, string)
}

// An Executor boots what the artifacts hold.
type Executor struct {
	Board    Board
	Tarball  string           // in the artifact's zip: the build's root, gzipped
	Kernel   string           // in the tarball: the kernel to boot
	Limits   kernelimg.Limits // on what is read of an artifact
	Userland bool             // also send the tarball, to boot on a root built from it and run its tests
	LogDir   string           // the consoles of the jobs, kept
	Log      *slog.Logger
}

var _ executor.Executor = (*Executor)(nil)

func (e *Executor) log() *slog.Logger {
	if e.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return e.Log
}

// kernel is the artifact's kernel.  The errors are a *executor.Refusal
// for what is wrong with the artifact, and the lab's own for what is
// wrong with reading it.
func (e *Executor) kernel(a executor.Artifact) ([]byte, error) {
	kern, err := kernelimg.Extract(a.Path, e.Tarball, e.Kernel, e.Limits)
	var pe *fs.PathError
	switch {
	case errors.Is(err, kernelimg.ErrNoKernel):
		return nil, &executor.Refusal{Kind: executor.NothingToTest, Title: "No " + e.Kernel + " in the build",
			Detail: fmt.Sprintf("%s has no %s in %s", a.Name, e.Kernel, e.Tarball)}
	case errors.As(err, &pe) && pe.Path == a.Path:
		return nil, err // the file, not what is in it
	case err != nil:
		return nil, e.unusable(a, err)
	}
	if err := kernelimg.Validate(kern); err != nil {
		return nil, e.unusable(a, err)
	}
	return kern, nil
}

func (e *Executor) unusable(a executor.Artifact, err error) error {
	return &executor.Refusal{Kind: executor.Unusable, Title: "Kernel unusable",
		Detail: fmt.Sprintf("%s from %s: %v", e.Kernel, a.Name, err)}
}

// Inspect finds the kernel in the artifact.
func (e *Executor) Inspect(ctx context.Context, a executor.Artifact) (executor.Subject, error) {
	if err := ctx.Err(); err != nil {
		return executor.Subject{}, err
	}
	kern, err := e.kernel(a)
	if err != nil {
		return executor.Subject{}, err
	}
	return executor.Subject{Facts: []executor.Fact{
		{Name: "kernel", Value: e.Kernel},
		{Name: "sha256", Value: fmt.Sprintf("%x", sha256.Sum256(kern))},
		{Name: "size", Value: fmt.Sprintf("%d bytes", len(kern))},
	}}, nil
}

// Run boots the kernel and, with Userland, its root.
func (e *Executor) Run(ctx context.Context, r executor.Request) (executor.Report, error) {
	if err := ctx.Err(); err != nil {
		return executor.Report{}, err
	}
	// The test bed is untouched until the job is on its way to it.
	lab := func(err error) (executor.Report, error) {
		return executor.Report{Verdict: executor.Infra, Reason: err.Error(), Healthy: true}, nil
	}
	kern, err := e.kernel(r.Artifact)
	if err != nil {
		return lab(err)
	}
	var nonce [8]byte
	rand.Read(nonce[:])
	bj := board.Job{Nonce: hex.EncodeToString(nonce[:]), Kernel: kern}
	if e.Userland {
		var tarball bytes.Buffer
		if err := kernelimg.Tarball(r.Artifact.Path, e.Tarball, &tarball, e.Limits); err != nil {
			return lab(fmt.Errorf("the userland of %s: %w", r.Artifact.Name, err))
		}
		bj.Userland = tarball.Bytes()
	}
	if err := os.MkdirAll(e.LogDir, 0750); err != nil {
		return lab(err)
	}
	base := filepath.Join(e.LogDir, strings.ReplaceAll(r.Job, ":", "-"))
	raw, err := os.Create(base + ".raw")
	if err != nil {
		return lab(err)
	}
	defer raw.Close()
	bj.RawLog = raw

	rep, err := e.Board.Run(ctx, bj)
	if ctx.Err() != nil {
		return executor.Report{}, ctx.Err()
	}
	if werr := os.WriteFile(base+".txt", []byte(text(rep, err)), 0640); werr != nil {
		e.log().Warn("log", "job", r.Job, "err", werr)
	}
	return report(rep, err), nil
}

// text is the job's console as the lab keeps it: the lines, stamped, and
// the verdict.
func text(rep board.Report, err error) string {
	var b strings.Builder
	for _, l := range rep.Lines {
		fmt.Fprintf(&b, "%9.3f %s\n", l.At.Seconds(), l.Text)
	}
	fmt.Fprintf(&b, "verdict: %s (stage %v) after %v: %s\n", rep.Verdict, rep.Stage, rep.Duration, rep.Reason)
	if err != nil {
		fmt.Fprintf(&b, "error: %v\n", err)
	}
	return b.String()
}

// report is the board's report and error as the contract's report.  An
// error with no verdict is a lab that failed; with one, a verdict that
// stands and a way back to Linux that failed.
func report(rep board.Report, err error) executor.Report {
	out := executor.Report{
		Verdict:  executor.Verdict(rep.Verdict),
		Reason:   rep.Reason,
		Stage:    rep.Stage.String(),
		Duration: rep.Duration,
		Healthy:  rep.Healthy,
		Health:   rep.Health,
	}
	known := rep.Verdict == console.Pass || rep.Verdict == console.Fail || rep.Verdict == console.Infra
	switch {
	case err != nil && !known:
		out.Verdict, out.Reason, out.Healthy = executor.Infra, err.Error(), false
	case err != nil:
		out.Healthy, out.Health = false, err.Error()
	case !known:
		out.Verdict, out.Reason = executor.Infra, "the board gave no verdict"
	}
	if out.Verdict == executor.Pass {
		out.Title = fmt.Sprintf("Booted in %.0fs", rep.Duration.Seconds())
		if rep.Stage >= console.StageTests {
			out.Title = fmt.Sprintf("Booted and passed the userland tests in %.0fs", rep.Duration.Seconds())
		}
	}
	out.Log = make([]executor.Line, len(rep.Lines))
	for i, l := range rep.Lines {
		out.Log[i] = executor.Line{At: l.At, Text: l.Text}
	}
	return out
}

// Recover has the board brought back to Linux.
func (e *Executor) Recover(ctx context.Context) (bool, string) { return e.Board.Recover(ctx) }
