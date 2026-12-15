package boot

import (
	"context"
	"errors"
	"fmt"
	"io"

	"nixy/internal/expect"
)

// A Check is one test on a booted machine's console.  The checks of a
// boot share it, so each starts at the shell's prompt and leaves it
// there; the first gets the boot, and should wait for the prompt.
type Check struct {
	Name   string
	Doc    string
	Script func(c *expect.C)
}

// A Result is how a check went: Err is nil if it passed, ErrNotRun if
// an earlier one failed.
type Result struct {
	Name string
	Err  error
}

// ErrNotRun is the result of the checks after a failure.
var ErrNotRun = errors.New("not run")

// RunChecks boots job on m and runs checks at its console, in order, up
// to the first failure, reporting each as it ends.  log, if not nil,
// gets the console, with a line after each check that says how it
// went, as does the boot's Log.  The error is the machine's: it could
// not run the job, the first check's boot did not start, or the machine
// would not stop.
func RunChecks(ctx context.Context, m Machine, job Job, checks []Check, log io.Writer, report func(Result)) ([]Result, error) {
	var results []Result
	_, _, err := Drive(ctx, m, job, func(s *expect.Session, started func() error) error {
		s.Log = tee(s.Log, log)
		failed := false
		for i, ch := range checks {
			r := Result{Name: ch.Name, Err: ErrNotRun}
			if !failed {
				r.Err = expect.Script(s, ch.Script)
				if s.Log != nil {
					fmt.Fprintf(s.Log, "\n[check %s: %s]\n", ch.Name, verdict(r.Err))
				}
				failed = r.Err != nil
			}
			if i == 0 && started() != nil {
				// A failed boot fails the machine, not the check.
				return nil
			}
			results = append(results, r)
			if report != nil {
				report(r)
			}
		}
		return nil
	})
	return results, err
}

func verdict(err error) string {
	if err == nil {
		return "PASS"
	}
	return "FAIL: " + err.Error()
}

// SelectChecks returns the checks named, the first of all whether named
// or not, since it boots; or all of them if none are.
func SelectChecks(all []Check, names []string) ([]Check, error) {
	if len(names) == 0 {
		return all, nil
	}
	r := []Check{all[0]}
	for _, n := range names {
		if n == all[0].Name {
			continue
		}
		var found *Check
		for i := range all {
			if all[i].Name == n {
				found = &all[i]
			}
		}
		if found == nil {
			return nil, fmt.Errorf("no check %s", n)
		}
		r = append(r, *found)
	}
	return r, nil
}
