package qemutest

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
)

// Select returns the tests named or, if none are, the ones for kernel:
// those whose Kernel is its file name, or the 9rva23 ones if there are
// none, as qemutest.sh runs all of the top directory's.
func Select(kernel string, names []string) ([]*Test, error) {
	var r []*Test
	if len(names) == 0 {
		r = For(filepath.Base(kernel))
		if len(r) == 0 {
			r = For("")
		}
		return r, nil
	}
	for _, n := range names {
		var found *Test
		for _, t := range Tests {
			if t.Name == n {
				found = t
			}
		}
		if found == nil {
			return nil, fmt.Errorf("no test %s", n)
		}
		r = append(r, found)
	}
	return r, nil
}

// For returns the tests for the kernel named; "" or "9rva23" are the
// same.
func For(kernel string) []*Test {
	if kernel == "9rva23" {
		kernel = ""
	}
	var r []*Test
	for _, t := range Tests {
		if t.Kernel == kernel {
			r = append(r, t)
		}
	}
	return r
}

// RunAll runs tests, jobs at a time, and reports each result as it
// comes, in the tests' order.
func RunAll(ctx context.Context, tests []*Test, kernel, out string, jobs int, report func(Result)) []Result {
	if jobs < 1 {
		jobs = 1
	}
	results := make([]Result, len(tests))
	done := make([]chan struct{}, len(tests))
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for i, t := range tests {
		done[i] = make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done[i])
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = Run(ctx, t, kernel, out)
		}()
	}
	for i := range tests {
		<-done[i]
		if report != nil {
			report(results[i])
		}
	}
	wg.Wait()
	return results
}
