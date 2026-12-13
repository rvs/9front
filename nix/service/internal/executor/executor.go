// Package executor is the contract between the controller, which deals
// with GitHub, and the test side, which deals with the test bed.
//
// The controller finds builds worth testing, downloads each one's
// artifact and reports the outcome on GitHub as a check run.  It knows
// nothing of boards, consoles, kernels or QEMU: to it a test is an
// artifact going in and a Report coming out.  An Executor knows nothing
// of runs, pull requests, check runs or tokens: it is given a file and
// says what happened when it tested what the file holds.  Neither side
// imports the other, only this package.
//
// An Executor is used by one goroutine at a time: the controller never
// calls Inspect, Run or Recover while another of them is running.
//
// # Calls
//
// Inspect says whether the artifact has anything to test, and what, so
// that the controller announces only runs that will be tested, and has
// the facts for its report.  It is cheap and repeatable and does not
// touch the test bed.  The controller calls it when it announces a job
// and again when it starts it.
//
// Run tests the artifact and returns a Report, which has a Verdict even
// when the lab itself failed (Infra).  The error is for the one thing
// that is not a result: ctx ended, the test was abandoned and the test
// bed is in an unknown state, to be dealt with by Recover.  Run is only
// called with an artifact that Inspect accepted.
//
// Recover brings the test bed to a state in which Run works, however
// long that takes (a board is power cycled), and says whether it did.
// The controller calls it before the first job after a restart, and
// after any job whose Report is not Healthy; if it fails, the
// controller does not call Run, and calls Recover again later.
//
// # Artifacts
//
// The artifact is a file the controller downloaded from the build, a
// zip as GitHub serves them.  It belongs to the controller, who keeps
// it until the job is over: the executor reads it, never writes or
// removes it, and keeps nothing of it after returning (it may be read
// again for each call).  Artifacts are what whoever opened the pull
// request made them, so an executor reads them under limits and never
// unpacks them where they could do harm.
//
// # Records
//
// An executor keeps its own records of each job (console logs, say),
// named by Request.Job, in a place of its own.  The controller does not
// know where, and does not need to: what is worth showing on GitHub is
// in the Report.
package executor

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// An Executor tests build artifacts on a test bed.
type Executor interface {
	Inspect(ctx context.Context, a Artifact) (Subject, error)
	Run(ctx context.Context, r Request) (Report, error)
	Recover(ctx context.Context) (ok bool, why string)
}

// An Artifact is a build's output, a file the controller downloaded.
type Artifact struct {
	Name string // the build's name for it, to show: "9front-riscv64-<sha>"
	Path string // the zip file
}

// A Subject is what Run would test in an artifact, as facts the
// controller shows with the report: the kernel's name, its checksum,
// its size.
type Subject struct {
	Facts []Fact
}

// A Fact is one line of what is tested.
type Fact struct {
	Name  string // "kernel", "sha256", "size"
	Value string
}

// A Request is one test.
type Request struct {
	// Job names the test in the executor's records.  It is the
	// controller's key of the job, such as "run:7:1": unique, stable
	// over retries, not a file name.
	Job      string
	Artifact Artifact
}

// A Verdict is how a test ended.
type Verdict string

const (
	Pass  Verdict = "pass"
	Fail  Verdict = "fail"  // what was tested failed
	Infra Verdict = "infra" // the lab failed: it says nothing of what was tested
)

// A Line is one line the test bed printed, stamped with the time since
// the test began.
type Line struct {
	At   time.Duration
	Text string
}

// A Report is what a test found.
type Report struct {
	Verdict Verdict
	// Reason is why, in a line: "kernel printed "bootargs is"".
	Reason string
	// Title is the headline of a passing test, if the executor has a
	// better one than the controller's; the controller words the
	// others from the verdict and the reason.
	Title string
	// Stage is how far the test got, in words, if it has stages.
	Stage    string
	Duration time.Duration // of the test, not of the lab around it
	// Log is what the test bed printed, for the controller to show the
	// end of, within the limits of GitHub.  The executor keeps all of it
	// in its records.
	Log []Line
	// Healthy says the test bed is usable for the next job.  If it
	// is not, Health says why, and the controller calls Recover before
	// the next Run.
	Healthy bool
	Health  string
}

// Validate says what is wrong with a report that the controller could
// not use.
func (r Report) Validate() error {
	switch r.Verdict {
	case Pass:
	case Fail, Infra:
		if r.Reason == "" {
			return fmt.Errorf("verdict %s without a reason", r.Verdict)
		}
	default:
		return fmt.Errorf("verdict %q", r.Verdict)
	}
	if r.Duration < 0 {
		return fmt.Errorf("duration %v", r.Duration)
	}
	for i := 1; i < len(r.Log); i++ {
		if r.Log[i].At < r.Log[i-1].At {
			return fmt.Errorf("log line %d is stamped %v, before line %d at %v", i, r.Log[i].At, i-1, r.Log[i-1].At)
		}
	}
	return nil
}

// A RefusalKind says why an executor will not test an artifact.
type RefusalKind int

const (
	// NothingToTest: the artifact is sound but has nothing for this
	// executor, as a build from before the board's kernel existed.  It
	// is no one's failure: the controller does not report such a run, or
	// ends its check run neutral.
	NothingToTest RefusalKind = iota + 1
	// Unusable: the artifact has what to test, but it cannot be
	// tested, as a kernel that is not an image.  It is the build's
	// failure.
	Unusable
)

// A Refusal is the error of Inspect for an artifact that will not be
// tested.  Any other error of Inspect is the lab's: the artifact could
// not be read.
type Refusal struct {
	Kind   RefusalKind
	Title  string // a headline: "No riscv64/9bvf in the build"
	Detail string // what is the matter, as a sentence without its full stop
}

func (e *Refusal) Error() string { return e.Detail }

// Refused returns the refusal in err, or nil.
func Refused(err error) *Refusal {
	var r *Refusal
	if errors.As(err, &r) {
		return r
	}
	return nil
}
