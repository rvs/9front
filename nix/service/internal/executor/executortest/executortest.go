// Package executortest has what tests of the two sides of an
// executor.Executor need: a fake executor for the controller's tests,
// and Conformance, which holds an implementation to the contract.
package executortest

import (
	"context"
	"os"
	"sync"
	"time"

	"bvflab/internal/executor"
)

// A Seen is a call of the fake: what the artifact held when it was made.
type Seen struct {
	Job      string // of a Run
	Artifact executor.Artifact
	Data     []byte
}

// A Fake is an executor that does what it is told and remembers what it
// was asked.  Set its fields before the calls they are for.
type Fake struct {
	mu sync.Mutex

	// Facts are what Inspect returns for an artifact it accepts.
	Facts []executor.Fact
	// InspectErr is what Inspect returns: nil, a *executor.Refusal or a
	// plain error; Refuse overrides it for the artifacts it names.
	InspectErr error
	Refuse     map[string]error
	// Report is what Run returns, with RunErr.  Its zero value is a
	// passing test.
	Report executor.Report
	RunErr error
	// OnRun, if set, is called by Run before it returns.
	OnRun func(ctx context.Context, r executor.Request)
	// Down makes Recover fail with Why.
	Down bool
	Why  string

	Inspected []Seen
	Runs      []Seen
	Recovers  int
}

func read(a executor.Artifact) []byte {
	b, _ := os.ReadFile(a.Path)
	return b
}

// PassReport is a passing report of a test of 20 s that left the
// test bed healthy.
func PassReport() executor.Report {
	return executor.Report{
		Verdict:  executor.Pass,
		Reason:   `kernel printed "bootargs is"`,
		Stage:    "kernel",
		Duration: 20 * time.Second,
		Log: []executor.Line{
			{At: time.Second, Text: "U-Boot 2022.01"},
			{At: 20 * time.Second, Text: "bootargs is (tcp, local!device)"},
		},
		Healthy: true,
	}
}

func (f *Fake) Inspect(ctx context.Context, a executor.Artifact) (executor.Subject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Inspected = append(f.Inspected, Seen{Artifact: a, Data: read(a)})
	err, ok := f.Refuse[a.Name]
	if !ok {
		err = f.InspectErr
	}
	if err != nil {
		return executor.Subject{}, err
	}
	return executor.Subject{Facts: f.Facts}, nil
}

func (f *Fake) Run(ctx context.Context, r executor.Request) (executor.Report, error) {
	f.mu.Lock()
	f.Runs = append(f.Runs, Seen{Job: r.Job, Artifact: r.Artifact, Data: read(r.Artifact)})
	hook, rep, err := f.OnRun, f.Report, f.RunErr
	f.mu.Unlock()
	if hook != nil {
		hook(ctx, r)
	}
	if rep.Verdict == "" {
		rep = PassReport()
	}
	return rep, err
}

func (f *Fake) Recover(ctx context.Context) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Recovers++
	if f.Down {
		return false, f.Why
	}
	return true, ""
}
