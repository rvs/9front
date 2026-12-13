package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func userland(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for n, b := range files {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0755, Size: int64(len(b)), Typeflag: tar.TypeReg})
		tw.Write([]byte(b))
	}
	tw.Close()
	gz.Close()
	p := filepath.Join(t.TempDir(), "userland.tar.gz")
	os.WriteFile(p, buf.Bytes(), 0644)
	return p
}

func roots(t *testing.T) *TarRoots {
	d := t.TempDir()
	return &TarRoots{Dir: filepath.Join(d, "roots"), Link: filepath.Join(d, "root"), Test: "/usr/glenda/bin/rc/smoke"}
}

func TestTarRootsUnpacksTheRoot(t *testing.T) {
	g := roots(t)
	ul := userland(t, map[string]string{
		"rc/bin/termrc.local": "# the root's own\n",
		"sys/include/libc.h":  "libc",
		"riscv64/bin/rc":      "built",
		"riscv64/9bvf":        "kernel",
	})
	if err := g.Prepare(context.Background(), idA, ul, ""); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(g.Link, p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read("sys/include/libc.h") != "libc" || read("riscv64/bin/rc") != "built" {
		t.Error("not the tarball's files")
	}
	rc := read("rc/bin/termrc.local")
	if !strings.HasPrefix(rc, "# the root's own\n") || !strings.Contains(rc, "BVF-LAB-TESTS-PASS "+idA) ||
		!strings.Contains(rc, "if(/usr/glenda/bin/rc/smoke)") {
		t.Errorf("termrc.local:\n%s", rc)
	}
	if dst, _ := os.Readlink(g.Link); dst != filepath.Join(g.Dir, idA) {
		t.Errorf("link -> %s", dst)
	}

	if _, err := os.Stat(filepath.Join(g.Link, ScriptPath)); err == nil {
		t.Error("a script without one given")
	}

	// the next job replaces the root
	if err := g.Prepare(context.Background(), idB, ul, ""); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(g.Dir); len(ents) != 1 || ents[0].Name() != idB {
		t.Errorf("roots: %v", ents)
	}
	if dst, _ := os.Readlink(g.Link); dst != filepath.Join(g.Dir, idB) {
		t.Errorf("link -> %s", dst)
	}
}

// A root with no termrc.local gets one with the hook in it.
func TestTarRootsMakesTheHookFile(t *testing.T) {
	g := roots(t)
	if err := g.Prepare(context.Background(), idA, userland(t, map[string]string{"riscv64/bin/rc": "rc"}), ""); err != nil {
		t.Fatal(err)
	}
	rc, err := os.ReadFile(filepath.Join(g.Link, "rc/bin/termrc.local"))
	if err != nil || !strings.Contains(string(rc), "BVF-LAB-TESTS-PASS "+idA) {
		t.Errorf("termrc.local: %q %v", rc, err)
	}
}

func TestTarRootsFailures(t *testing.T) {
	ul := userland(t, map[string]string{"riscv64/bin/rc": "rc"})
	ctx := context.Background()
	g := roots(t)
	bad := filepath.Join(t.TempDir(), "bad.tar.gz")
	os.WriteFile(bad, []byte("not gzip"), 0644)
	if err := g.Prepare(ctx, idA, bad, ""); err == nil || !strings.Contains(err.Error(), "userland") {
		t.Errorf("bad userland: %v", err)
	}
	if err := g.Prepare(ctx, idA, ul+".gone", ""); err == nil {
		t.Error("prepared without the tarball")
	}
	if err := g.Prepare(ctx, "../x", ul, ""); err == nil {
		t.Error("accepted a bad job id")
	}
	g.Test = "smoke; rm -rf /"
	if err := g.Prepare(ctx, idA, ul, ""); err == nil {
		t.Error("accepted an unsafe test command")
	}
}

func TestTarRootsRunsTheJobsScript(t *testing.T) {
	g := roots(t)
	ul := userland(t, map[string]string{"riscv64/bin/rc": "built"})
	script := filepath.Join(t.TempDir(), "test.rc")
	os.WriteFile(script, []byte("echo BENCH-DONE\n"), 0o644)
	if err := g.Prepare(context.Background(), idA, ul, script); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(g.Link, ScriptPath)); err != nil || string(b) != "echo BENCH-DONE\n" {
		t.Errorf("%s: %q %v", ScriptPath, b, err)
	}
	rc, _ := os.ReadFile(filepath.Join(g.Link, "rc/bin/termrc.local"))
	if !strings.Contains(string(rc), "if(rc "+ScriptPath+")") || strings.Contains(string(rc), "smoke") {
		t.Errorf("termrc.local:\n%s", rc)
	}
	if err := g.Prepare(context.Background(), idB, ul, script+".gone"); err == nil {
		t.Error("prepared without the script")
	}
}

type fakeRoots struct {
	err  error
	jobs []string
}

func (f *fakeRoots) Prepare(ctx context.Context, id, userland, script string) error {
	b, _ := os.ReadFile(userland)
	f.jobs = append(f.jobs, id+" "+string(b))
	if script != "" {
		s, _ := os.ReadFile(script)
		f.jobs[len(f.jobs)-1] += " script " + string(s)
	}
	return f.err
}

func TestAgentRunsUserlandJobs(t *testing.T) {
	a, b, _ := newAgent(t, true)
	fr := &fakeRoots{}
	a.Userland = &Userland{Roots: fr, BootArgs: "console=0 nobootprompt=tcp", Timeout: 7,
		Fail: []*regexp.Regexp{regexp.MustCompile(`bootargs is`)}}
	a.Start(context.Background())
	a.Spool.SubmitJob(idA, Submission{Kernel: kernel(t), Userland: []byte("U")}, t0)
	a.Spool.Submit(idB, kernel(t), t0.Add(1))
	a.Step(context.Background())
	a.Step(context.Background())
	if len(fr.jobs) != 1 || fr.jobs[0] != idA+" U" {
		t.Fatalf("roots %q", fr.jobs)
	}
	if len(b.jobs) != 2 {
		t.Fatalf("%d boots", len(b.jobs))
	}
	j := b.jobs[0]
	if j.BootArgs != "console=0 nobootprompt=tcp" || j.Timeout != 7 || len(j.Fail) != 2 ||
		!j.Pass[0].MatchString("BVF-LAB-TESTS-PASS "+idA) || j.Pass[0].MatchString("BVF-LAB-TESTS-PASS "+idB) ||
		!j.Fail[1].MatchString("BVF-LAB-TESTS-FAIL "+idA+" smoke 3") {
		t.Errorf("%+v", j)
	}
	if k := b.jobs[1]; k.BootArgs != "" || k.Pass != nil || k.Timeout != 0 {
		t.Errorf("kernel-only job got userland settings: %+v", k)
	}
}

func TestAgentUserlandFailures(t *testing.T) {
	a, b, _ := newAgent(t, true)
	a.Start(context.Background())
	a.Spool.SubmitJob(idA, Submission{Kernel: kernel(t), Userland: []byte("U")}, t0)
	a.Step(context.Background())
	if st, _ := a.Spool.Status(idA); st.State != Done || !strings.Contains(st.Error, "does not run userland") {
		t.Errorf("%+v", st)
	}

	a.Userland = &Userland{Roots: &fakeRoots{err: errors.New("network down")}}
	a.Spool.SubmitJob(idB, Submission{Kernel: kernel(t), Userland: []byte("U")}, t0)
	a.Step(context.Background())
	st, _ := a.Spool.Status(idB)
	if st.State != Done || !strings.Contains(st.Error, "build the root: network down") {
		t.Errorf("%+v", st)
	}
	if len(b.jobs) != 0 || a.unhealthy {
		t.Errorf("%d boots, unhealthy %v: the board was not touched", len(b.jobs), a.unhealthy)
	}
}
