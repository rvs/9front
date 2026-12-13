package executor

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "bvflab/"

// importsOf are the imports of the Go files of a package of internal/,
// or of its tests, each with the files that have it.
func importsOf(t *testing.T, dir string, tests bool) map[string][]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("%s: %v, %d files", dir, err, len(files))
	}
	out := map[string][]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") != tests {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			out[p] = append(out[p], filepath.Base(f))
		}
	}
	return out
}

// onlyThese fails for every import of the module that is not in ok.
func onlyThese(t *testing.T, dir string, ok ...string) {
	t.Helper()
	for p, files := range importsOf(t, dir, false) {
		if strings.HasPrefix(p, module) && !slices.Contains(ok, p) {
			t.Errorf("%s imports %s (%v); it may import %v", dir, p, files, ok)
		}
	}
}

// The controller and the test side meet only in this package.  The
// controller is GitHub and the state file; the executor is not.
func TestTheControllerKnowsOnlyTheContract(t *testing.T) {
	onlyThese(t, "controller", module+"internal/github", module+"internal/state", module+"internal/executor")
}

func TestTheContractKnowsNeitherSide(t *testing.T) {
	onlyThese(t, "executor")
	onlyThese(t, "executor/executortest", module+"internal/executor")
}

func TestTheBoardsExecutorKnowsNothingOfGitHub(t *testing.T) {
	for p, files := range importsOf(t, "boardexec", false) {
		for _, bad := range []string{"github", "githubtest", "state", "controller", "integration"} {
			if p == module+"internal/"+bad {
				t.Errorf("boardexec imports %s (%v)", p, files)
			}
		}
	}
}

// Whoever joins the two sides is the program, and the tests of the join.
func TestOnlyTheProgramJoinsTheSides(t *testing.T) {
	joiners := []string{"cmd/nixy", "internal/integration"}
	var found []string
	err := filepath.WalkDir(filepath.Join("..", ".."), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		af, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir, _ := filepath.Rel(filepath.Join("..", ".."), filepath.Dir(p))
		dir = filepath.ToSlash(dir)
		for _, im := range af.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			if (path == module+"internal/controller" || path == module+"internal/boardexec") &&
				!slices.Contains(joiners, dir) && dir != "internal/controller" && dir != "internal/boardexec" {
				t.Errorf("%s imports %s", p, path)
			}
			if path == module+"internal/controller" || path == module+"internal/boardexec" {
				found = append(found, dir)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range joiners {
		if !slices.Contains(found, j) {
			t.Errorf("%s does not join the sides any more: the test is stale", j)
		}
	}
}
