package agent

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Roots builds the root file system that a userland job's kernel
// mounts, from the job's tarball.
type Roots interface {
	// Prepare builds job id's root from the userland tarball, a
	// file; the system runs script, a file, if not empty, instead
	// of the usual tests.
	Prepare(ctx context.Context, id, userland, script string) error
}

// TarRoots builds each job's root in Dir by unpacking the job's
// tarball, the complete root that the CI made, and points Link, which
// the file server serves, at it.  Only the latest root is kept.
type TarRoots struct {
	Dir  string // holds one tree per job
	Link string // symlink to the current tree
	Test string // rc command line run by the booted system
	Tar  string // default "tar"
}

var reTest = regexp.MustCompile(`^[A-Za-z0-9/._ =-]+$`)

// Hook is appended to the root's /rc/bin/termrc.local, which termrc
// runs early: in the background, it waits for the network, then runs
// the tests and prints their result, with the job's nonce, on the
// console.
func Hook(nonce, test string) (string, error) {
	if !reNonce.MatchString(nonce) || !reTest.MatchString(test) {
		return "", fmt.Errorf("bad nonce %q or test %q", nonce, test)
	}
	return fmt.Sprintf(`
# nixy job %[1]s: run the userland tests once the network is up
{
	for(i in `+"`"+`{seq 60})
		test -e /net/dns || sleep 1
	echo BVF-LAB-TESTS-START %[1]s
	if(%[2]s) echo BVF-LAB-TESTS-PASS %[1]s
	if not echo BVF-LAB-TESTS-FAIL %[1]s $status
} </dev/null >/dev/cons >[2=1] &
`, nonce, test), nil
}

var reNonce = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

func run(c *exec.Cmd) error {
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(c.Args[:min(2, len(c.Args))], " "), err, lastLine(stderr.String()))
	}
	return nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// ScriptPath is where a job's test script goes in its root.
const ScriptPath = "/rc/bin/bvf-lab-test"

func (g *TarRoots) Prepare(ctx context.Context, id, userland, script string) error {
	if err := checkID(id); err != nil {
		return err
	}
	test := g.Test
	if script != "" {
		test = "rc " + ScriptPath
	}
	hook, err := Hook(id, test)
	if err != nil {
		return err
	}
	tree := filepath.Join(g.Dir, id)
	if err := os.RemoveAll(tree); err != nil {
		return err
	}
	if err := os.MkdirAll(tree, 0755); err != nil {
		return err
	}
	untar := exec.CommandContext(ctx, cmp.Or(g.Tar, "tar"), "-x", "-z", "-f", userland, "-C", tree)
	untar.Env = append(os.Environ(), "LC_ALL=C")
	if err := run(untar); err != nil {
		return fmt.Errorf("unpack the userland: %w", err)
	}
	rc := filepath.Join(tree, "rc", "bin")
	if err := os.MkdirAll(rc, 0755); err != nil {
		return err
	}
	if script != "" {
		b, err := os.ReadFile(script)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tree, ScriptPath), b, 0644); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(filepath.Join(rc, "termrc.local"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	_, err = f.WriteString(hook)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}

	tmp := g.Link + ".new"
	os.Remove(tmp)
	if err := os.Symlink(tree, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, g.Link); err != nil {
		return err
	}
	ents, _ := os.ReadDir(g.Dir)
	for _, e := range ents {
		if e.Name() != id {
			os.RemoveAll(filepath.Join(g.Dir, e.Name()))
		}
	}
	return nil
}
