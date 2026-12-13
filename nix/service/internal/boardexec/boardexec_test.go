package boardexec

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bvflab/internal/board"
	"bvflab/internal/console"
	"bvflab/internal/executor"
	"bvflab/internal/executor/executortest"
	"bvflab/internal/githubtest"
	"bvflab/internal/kernelimg"
)

var limits = kernelimg.Limits{MaxZip: 1 << 20, MaxTarball: 1 << 20, MaxKernel: 1 << 20, MaxEntries: 100}

func kernelBytes(t *testing.T) []byte {
	b, err := os.ReadFile("../kernelimg/testdata/9bvf10.head")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// artifact writes the zip that upload-artifact makes of a tarball of
// files, and names it as a build would.
func artifact(t *testing.T, files map[string][]byte) executor.Artifact {
	z, err := githubtest.ArtifactZip("riscv64.tar.gz", files)
	if err != nil {
		t.Fatal(err)
	}
	return write(t, z)
}

func write(t *testing.T, b []byte) executor.Artifact {
	p := filepath.Join(t.TempDir(), "artifact.zip")
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	return executor.Artifact{Name: "9front-riscv64-abc", Path: p}
}

func withKernel(t *testing.T, kern []byte) executor.Artifact {
	return artifact(t, map[string][]byte{"riscv64/9rva23": []byte("other"), "riscv64/9bvf": kern})
}

type fakeBoard struct {
	report  board.Report
	err     error
	jobs    []board.Job
	healthy bool
	recover int
	hook    func(ctx context.Context)
}

func (b *fakeBoard) Run(ctx context.Context, j board.Job) (board.Report, error) {
	b.jobs = append(b.jobs, j)
	if j.RawLog != nil {
		j.RawLog.Write([]byte("raw console\r\n"))
	}
	if b.hook != nil {
		b.hook(ctx)
	}
	return b.report, b.err
}

func (b *fakeBoard) Recover(ctx context.Context) (bool, string) {
	b.recover++
	if b.healthy {
		return true, ""
	}
	return false, "no login"
}

func passReport() board.Report {
	return board.Report{
		Result:   console.Result{Verdict: console.Pass, Stage: console.StageKernel, Reason: `kernel printed "bootargs is"`},
		Lines:    []console.Line{{At: time.Second, Text: "U-Boot 2022.01"}, {At: 20 * time.Second, Text: "bootargs is (tcp, local!device)"}},
		Duration: 20 * time.Second,
		Healthy:  true,
	}
}

func setup(t *testing.T) (*Executor, *fakeBoard) {
	b := &fakeBoard{report: passReport(), healthy: true}
	return &Executor{Board: b, Tarball: "riscv64.tar.gz", Kernel: "riscv64/9bvf", Limits: limits, LogDir: filepath.Join(t.TempDir(), "logs")}, b
}

func TestConforms(t *testing.T) {
	e, _ := setup(t)
	executortest.Conformance(t, e, executortest.Case{
		Good:    withKernel(t, kernelBytes(t)),
		Nothing: artifact(t, map[string][]byte{"riscv64/9rva23": []byte("other")}),
		Broken:  withKernel(t, []byte(strings.Repeat("x", 100))),
	})
}

func TestInspectSaysWhatItWouldBoot(t *testing.T) {
	e, b := setup(t)
	s, err := e.Inspect(context.Background(), withKernel(t, kernelBytes(t)))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range s.Facts {
		got[f.Name] = f.Value
	}
	if got["kernel"] != "riscv64/9bvf" || len(got["sha256"]) != 64 || !strings.HasSuffix(got["size"], " bytes") {
		t.Errorf("%+v", s)
	}
	if len(b.jobs) != 0 {
		t.Error("Inspect used the board")
	}
}

func TestInspectRefusals(t *testing.T) {
	e, _ := setup(t)
	good := kernelBytes(t)
	for name, tt := range map[string]struct {
		a      executor.Artifact
		kind   executor.RefusalKind
		title  string
		detail string
	}{
		"no kernel": {artifact(t, map[string][]byte{"riscv64/9rva23": []byte("other")}),
			executor.NothingToTest, "No riscv64/9bvf in the build", "9front-riscv64-abc has no riscv64/9bvf in riscv64.tar.gz"},
		"no tarball": {write(t, zipOf(t, "other.txt", "x")),
			executor.NothingToTest, "No riscv64/9bvf in the build", "9front-riscv64-abc has no riscv64/9bvf in riscv64.tar.gz"},
		"not an image": {withKernel(t, []byte(strings.Repeat("x", 100))),
			executor.Unusable, "Kernel unusable", "RISC-V image header"},
		"not a zip": {write(t, []byte("this is not a zip")),
			executor.Unusable, "Kernel unusable", "9front-riscv64-abc: artifact zip"},
		"too big": {withKernel(t, append(append([]byte{}, good...), make([]byte, 2<<20)...)),
			executor.Unusable, "Kernel unusable", "riscv64/9bvf"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.Inspect(context.Background(), tt.a)
			r := executor.Refused(err)
			if r == nil || r.Kind != tt.kind || r.Title != tt.title || !strings.Contains(r.Detail, tt.detail) {
				t.Fatalf("%#v", err)
			}
		})
	}
}

func zipOf(t *testing.T, name, body string) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, _ := w.Create(name)
	io.WriteString(f, body)
	w.Close()
	return b.Bytes()
}

// A file that cannot be read says nothing about the build.
func TestAnUnreadableArtifactIsTheLabsTrouble(t *testing.T) {
	e, _ := setup(t)
	_, err := e.Inspect(context.Background(), executor.Artifact{Name: "x", Path: filepath.Join(t.TempDir(), "gone.zip")})
	if err == nil || executor.Refused(err) != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%#v", err)
	}
}

func TestRunBootsTheKernelAndKeepsTheConsole(t *testing.T) {
	e, b := setup(t)
	rep, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.jobs) != 1 || !bytes.Equal(b.jobs[0].Kernel, kernelBytes(t)) || len(b.jobs[0].Nonce) != 16 || b.jobs[0].Userland != nil {
		t.Fatalf("board jobs %+v", b.jobs)
	}
	if rep.Verdict != executor.Pass || rep.Reason != `kernel printed "bootargs is"` || rep.Title != "Booted in 20s" || rep.Stage != "kernel" ||
		rep.Duration != 20*time.Second || !rep.Healthy || len(rep.Log) != 2 || rep.Log[1].Text != "bootargs is (tcp, local!device)" || rep.Log[1].At != 20*time.Second {
		t.Fatalf("%+v", rep)
	}
	raw, err := os.ReadFile(filepath.Join(e.LogDir, "run-1-1.raw"))
	if err != nil || string(raw) != "raw console\r\n" {
		t.Errorf("raw log %q %v", raw, err)
	}
	if txt, _ := os.ReadFile(filepath.Join(e.LogDir, "run-1-1.txt")); !strings.Contains(string(txt), "bootargs is") || !strings.Contains(string(txt), "verdict: pass") {
		t.Errorf("text log %q", txt)
	}
}

func TestEveryRunHasANonceOfItsOwn(t *testing.T) {
	e, b := setup(t)
	a := withKernel(t, kernelBytes(t))
	for range 2 {
		if _, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: a}); err != nil {
			t.Fatal(err)
		}
	}
	if b.jobs[0].Nonce == b.jobs[1].Nonce {
		t.Fatalf("nonce %s twice", b.jobs[0].Nonce)
	}
}

func TestRunReportsAFailingKernel(t *testing.T) {
	e, b := setup(t)
	b.report.Verdict, b.report.Reason = console.Fail, `kernel printed "panic: fault"`
	rep, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
	if err != nil || rep.Verdict != executor.Fail || rep.Title != "" || rep.Reason != `kernel printed "panic: fault"` {
		t.Fatalf("%+v %v", rep, err)
	}
}

func TestUserlandTestsSendTheTarball(t *testing.T) {
	e, b := setup(t)
	e.Userland = true
	b.report.Stage = console.StageTests
	a := withKernel(t, kernelBytes(t))
	rep, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: a})
	if err != nil {
		t.Fatal(err)
	}
	z, _ := os.ReadFile(a.Path)
	zr, err := zip.NewReader(bytes.NewReader(z), int64(len(z)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("riscv64.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	tarball, _ := io.ReadAll(f)
	if len(b.jobs) != 1 || !bytes.Equal(b.jobs[0].Userland, tarball) || !bytes.Equal(b.jobs[0].Kernel, kernelBytes(t)) {
		t.Fatalf("board jobs %+v", b.jobs)
	}
	if rep.Title != "Booted and passed the userland tests in 20s" || rep.Stage != "userland tests" {
		t.Errorf("%+v", rep)
	}
}

func TestLabTroubleBeforeTheBoardIsInfraAndTheBoardIsFine(t *testing.T) {
	e, b := setup(t)
	e.LogDir = filepath.Join(t.TempDir(), "file")
	os.WriteFile(e.LogDir, nil, 0600) // a file where the directory should be
	rep, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
	if err != nil || rep.Verdict != executor.Infra || !rep.Healthy || len(b.jobs) != 0 || rep.Validate() != nil {
		t.Fatalf("%+v %v, %d boots", rep, err, len(b.jobs))
	}
}

func TestBoardError(t *testing.T) {
	t.Run("no verdict is the lab's failure", func(t *testing.T) {
		e, b := setup(t)
		b.report, b.err = board.Report{}, errors.New("board stage: no route to host")
		rep, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
		if err != nil || rep.Verdict != executor.Infra || rep.Reason != "board stage: no route to host" || rep.Healthy || rep.Validate() != nil {
			t.Fatalf("%+v %v", rep, err)
		}
		if txt, _ := os.ReadFile(filepath.Join(e.LogDir, "run-1-1.txt")); !strings.Contains(string(txt), "error: board stage: no route to host") {
			t.Errorf("text log %q", txt)
		}
	})
	// The kernel booted; a failing plug on the way back to Linux says
	// nothing against it.
	t.Run("the verdict stands when the way back to Linux fails", func(t *testing.T) {
		e, b := setup(t)
		b.err = errors.New("power off: plug unreachable")
		rep, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
		if err != nil || rep.Verdict != executor.Pass || rep.Healthy || rep.Health != "power off: plug unreachable" {
			t.Fatalf("%+v %v", rep, err)
		}
	})
	t.Run("no verdict and no error", func(t *testing.T) {
		e, b := setup(t)
		b.report.Verdict = console.Pending
		rep, err := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
		if err != nil || rep.Verdict != executor.Infra || rep.Validate() != nil {
			t.Fatalf("%+v %v", rep, err)
		}
	})
	t.Run("an unhealthy board stays so", func(t *testing.T) {
		e, b := setup(t)
		b.report.Healthy, b.report.Health = false, "no login"
		rep, _ := e.Run(context.Background(), executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
		if rep.Verdict != executor.Pass || rep.Healthy || rep.Health != "no login" {
			t.Fatalf("%+v", rep)
		}
	})
}

func TestRunAbandonedWithItsContext(t *testing.T) {
	e, b := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	b.hook = func(context.Context) { cancel() }
	_, err := e.Run(ctx, executor.Request{Job: "run:1:1", Artifact: withKernel(t, kernelBytes(t))})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(e.LogDir, "run-1-1.txt")); err == nil {
		t.Error("kept a console of an abandoned job")
	}
}

func TestRecoverIsTheBoards(t *testing.T) {
	e, b := setup(t)
	b.healthy = false
	if ok, why := e.Recover(context.Background()); ok || why != "no login" || b.recover != 1 {
		t.Fatalf("%v %q %d", ok, why, b.recover)
	}
}
