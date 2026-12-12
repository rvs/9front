// Package qemutest runs a checkout's kernel tests in QEMU.  The tests
// are the .t fragments in its .github/ci/qemutest and the program that
// runs them is its qemutest.sh, so a checkout is tested by its own
// tests and launcher: this package only chooses the fragments that suit
// a kernel and runs the script on each, a few at a time.  The console
// helpers in helpers.go are the ones that the ET-SoC-1 checks share with
// them.
package qemutest

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	testDir = ".github/ci/qemutest"
	script  = ".github/ci/qemutest.sh"
)

// Checkout returns the nearest directory, dir or one above it, that has
// file.
func Checkout(dir, file string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if st, err := os.Stat(filepath.Join(d, file)); err == nil && !st.IsDir() {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no %s in %s or above", file, dir)
		}
		d = parent
	}
}

// A Test is one fragment of a checkout's qemutest directory.
type Test struct {
	Name string // e.g. aia or rva20/smoke
	Doc  string // what it shows: its leading comment
}

// Result is how a test went.
type Result struct {
	Name string
	Err  error // nil if it passed
}

// Tests returns the fragments of repo's qemutest directory.
func Tests(repo string) ([]Test, error) {
	root := filepath.Join(repo, testDir)
	var r []Test
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".t" {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		r = append(r, Test{strings.TrimSuffix(filepath.ToSlash(rel), ".t"), doc(string(b))})
		return nil
	})
	return r, err
}

// doc is the comment at the top of a fragment.
func doc(src string) string {
	var r []string
	for _, l := range strings.Split(src, "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "#") {
			break
		}
		if l = strings.TrimSpace(l[1:]); l != "" {
			r = append(r, l)
		}
	}
	return strings.Join(r, " ")
}

// Select returns the tests of repo named or, if none are, the ones for
// kernel: those of rva20/ for 9rva20, of maxion/ for 9maxion except
// cpuwait, maxion/cpuwait alone for 9maxioncpuwait, and the top
// directory's for any other, as qemutest.sh runs all of those.
func Select(repo, kernel string, names []string) ([]Test, error) {
	all, err := Tests(repo)
	if err != nil {
		return nil, err
	}
	var r []Test
	if len(names) == 0 {
		for _, t := range all {
			if suits(t.Name, filepath.Base(kernel)) {
				r = append(r, t)
			}
		}
		if len(r) == 0 {
			return nil, fmt.Errorf("no tests for %s in %s", kernel, repo)
		}
		return r, nil
	}
	for _, n := range names {
		n = strings.TrimSuffix(n, ".t")
		i := 0
		for i < len(all) && all[i].Name != n {
			i++
		}
		if i == len(all) {
			return nil, fmt.Errorf("no test %s in %s", n, repo)
		}
		r = append(r, all[i])
	}
	return r, nil
}

// suits reports whether the test is one for the kernel named.
func suits(test, kernel string) bool {
	switch kernel {
	case "9rva20":
		return path.Dir(test) == "rva20"
	case "9maxion":
		return path.Dir(test) == "maxion" && test != "maxion/cpuwait"
	case "9maxioncpuwait":
		return test == "maxion/cpuwait"
	}
	return !strings.Contains(test, "/")
}

// Run boots kernel for t by running the checkout's qemutest.sh on it,
// with the logs in out.  The script and what it starts are a process
// group of their own, which is killed if ctx ends, so that no QEMU is
// left behind.
func Run(ctx context.Context, repo, kernel, out string, t Test) Result {
	r := Result{Name: t.Name}
	cmd := exec.CommandContext(ctx, filepath.Join(repo, script), "-o", out, kernel, t.Name)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	b, err := cmd.CombinedOutput()
	switch {
	case err == nil:
	case ctx.Err() != nil:
		r.Err = ctx.Err()
	case len(strings.TrimSpace(string(b))) != 0:
		r.Err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(b)))
	default:
		r.Err = err
	}
	return r
}

// RunAll runs tests, jobs at a time, and reports each result as it
// comes, in the tests' order.
func RunAll(ctx context.Context, repo, kernel, out string, tests []Test, jobs int, report func(Result)) []Result {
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
			results[i] = Run(ctx, repo, kernel, out, t)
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
