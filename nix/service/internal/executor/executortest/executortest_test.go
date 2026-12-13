package executortest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"bvflab/internal/executor"
)

// The fake keeps to the contract it stands in for.
func TestFakeConforms(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) executor.Artifact {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		return executor.Artifact{Name: name, Path: p}
	}
	f := &Fake{Facts: []executor.Fact{{Name: "kernel", Value: "k"}}}
	good, nothing, broken := write("good"), write("nothing"), write("broken")
	f.Refuse = map[string]error{
		"nothing": &executor.Refusal{Kind: executor.NothingToTest, Title: "T", Detail: "d"},
		"broken":  &executor.Refusal{Kind: executor.Unusable, Title: "T", Detail: "d"},
	}
	Conformance(t, abandoning{f}, Case{Good: good, Nothing: nothing, Broken: broken})
	if len(f.Runs) == 0 || string(f.Runs[0].Data) != "good" || f.Runs[0].Job != "run:1:1" || f.Recovers == 0 {
		t.Errorf("%+v", f)
	}
}

// abandoning makes the fake's Run end with its context, as Run must.
type abandoning struct{ *Fake }

func (a abandoning) Run(ctx context.Context, r executor.Request) (executor.Report, error) {
	rep, err := a.Fake.Run(ctx, r)
	if ctx.Err() != nil {
		return executor.Report{}, ctx.Err()
	}
	return rep, err
}
