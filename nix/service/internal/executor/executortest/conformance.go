package executortest

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"bvflab/internal/executor"
)

// A Case is the fixture of an implementation: the artifacts to test it
// with, and the test bed it runs on, which the test has set up to pass.
type Case struct {
	// Good is an artifact with something to test.
	Good executor.Artifact
	// Nothing is an artifact without: Inspect refuses it as
	// NothingToTest.  Unset if the executor has no such artifact.
	Nothing executor.Artifact
	// Broken is an artifact with something that cannot be tested:
	// Inspect refuses it as Unusable.  Unset likewise.
	Broken executor.Artifact
}

// Conformance holds e to the contract of the executor package.
func Conformance(t *testing.T, e executor.Executor, c Case) {
	ctx := context.Background()
	sum := func(a executor.Artifact) [32]byte {
		b, err := os.ReadFile(a.Path)
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(b)
	}
	refusal := func(t *testing.T, a executor.Artifact, kind executor.RefusalKind) {
		t.Helper()
		if a.Path == "" {
			t.Skip("no such artifact in the case")
		}
		_, err := e.Inspect(ctx, a)
		r := executor.Refused(err)
		if r == nil || r.Kind != kind || r.Title == "" || r.Detail == "" {
			t.Fatalf("Inspect = %#v, want a refusal of kind %d with a title and a detail", err, kind)
		}
	}

	t.Run("Inspect", func(t *testing.T) {
		s, err := e.Inspect(ctx, c.Good)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range s.Facts {
			if f.Name == "" || f.Value == "" {
				t.Errorf("fact %+v", f)
			}
		}
		again, err := e.Inspect(ctx, c.Good)
		if err != nil || !reflect.DeepEqual(s, again) {
			t.Errorf("Inspect twice: %+v, %+v, %v", s, again, err)
		}
	})
	t.Run("NothingToTest", func(t *testing.T) { refusal(t, c.Nothing, executor.NothingToTest) })
	t.Run("Unusable", func(t *testing.T) { refusal(t, c.Broken, executor.Unusable) })
	t.Run("Run", func(t *testing.T) {
		before := sum(c.Good)
		rep, err := e.Run(ctx, executor.Request{Job: "run:1:1", Artifact: c.Good})
		if err != nil {
			t.Fatal(err)
		}
		if err := rep.Validate(); err != nil {
			t.Errorf("%v: %+v", err, rep)
		}
		if sum(c.Good) != before {
			t.Error("Run changed the artifact")
		}
	})
	t.Run("RunAbandoned", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		done := make(chan error, 1)
		go func() {
			_, err := e.Run(cctx, executor.Request{Job: "run:2:1", Artifact: c.Good})
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Run with a done context returned %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("Run ignores its context")
		}
	})
	t.Run("Recover", func(t *testing.T) {
		if ok, why := e.Recover(ctx); !ok {
			t.Errorf("Recover failed: %s", why)
		}
	})
}
