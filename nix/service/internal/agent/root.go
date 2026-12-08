package agent

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Roots builds the root file system that a userland job's kernel
// mounts, from the job's commit and userland tarball.
type Roots interface {
	// Prepare builds job id's root from commit sha and the userland
	// tarball; the system runs script, a file, if not empty, instead
	// of the usual tests.
	Prepare(ctx context.Context, id, sha, userland, script string) error
}

// GitRoots builds each job's root in Dir from a checkout of the commit
// with the userland tarball unpacked over it, the way the CI makes a
// root, and points Link, which the file server serves, at it.  Only
// the latest root is kept.
type GitRoots struct {
	Source string // repository URL; the commit is fetched from it anonymously
	Mirror string // bare repository caching fetched commits
	Dir    string // holds one tree per job
	Link   string // symlink to the current tree
	Test   string // rc command line run by the booted system
	Git    string // default "git"
	Tar    string // default "tar"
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
# nix job %[1]s: run the userland tests once the network is up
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

func (g *GitRoots) cmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return c
}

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

func (g *GitRoots) Prepare(ctx context.Context, id, sha, userland, script string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if !reSHA.MatchString(sha) {
		return fmt.Errorf("bad commit %q", sha)
	}
	test := g.Test
	if script != "" {
		test = "rc " + ScriptPath
	}
	hook, err := Hook(id, test)
	if err != nil {
		return err
	}
	git, tar := cmp.Or(g.Git, "git"), cmp.Or(g.Tar, "tar")
	gd := "--git-dir=" + g.Mirror
	if _, err := os.Stat(g.Mirror); os.IsNotExist(err) {
		if err := run(g.cmd(ctx, git, "init", "-q", "--bare", g.Mirror)); err != nil {
			return err
		}
	}
	if g.cmd(ctx, git, gd, "cat-file", "-e", sha+"^{commit}").Run() != nil {
		if err := run(g.cmd(ctx, git, gd, "fetch", "-q", "--depth=1", g.Source, sha)); err != nil {
			return fmt.Errorf("fetch %s from %s: %w", sha, g.Source, err)
		}
	}

	tree := filepath.Join(g.Dir, id)
	if err := os.RemoveAll(tree); err != nil {
		return err
	}
	if err := os.MkdirAll(tree, 0755); err != nil {
		return err
	}
	archive := g.cmd(ctx, git, gd, "archive", sha)
	untar := g.cmd(ctx, tar, "-x", "-C", tree)
	pr, pw := io.Pipe()
	archive.Stdout, untar.Stdin = pw, pr
	var aerr error
	done := make(chan struct{})
	go func() {
		aerr = run(archive)
		pw.CloseWithError(aerr)
		close(done)
	}()
	uerr := run(untar)
	pr.CloseWithError(io.ErrClosedPipe)
	<-done
	if aerr != nil || uerr != nil {
		return fmt.Errorf("check out %s: %w", sha, cmp.Or(aerr, uerr))
	}
	if err := run(g.cmd(ctx, tar, "-x", "-z", "-f", userland, "-C", tree)); err != nil {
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
