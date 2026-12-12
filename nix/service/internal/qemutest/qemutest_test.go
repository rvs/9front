package qemutest

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// repo makes a checkout with files, by path.
func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// fragments makes a checkout whose tests have the names.
func fragments(t *testing.T, names ...string) string {
	files := map[string]string{}
	for _, n := range names {
		files[".github/ci/qemutest/"+n+".t"] = "# " + n + "\n"
	}
	return repo(t, files)
}

func names(tests []Test) []string {
	r := []string{}
	for _, t := range tests {
		r = append(r, t.Name)
	}
	return r
}

func TestCheckout(t *testing.T) {
	dir := repo(t, map[string]string{".github/ci/qemu": "#!/bin/sh\n", "a/b/c/x": ""})
	got, err := Checkout(filepath.Join(dir, "a/b/c"), ".github/ci/qemu")
	if err != nil || got != dir {
		t.Fatalf("got %q, %v; want %q", got, err, dir)
	}
	if got, err = Checkout(dir, ".github/ci/qemu"); err != nil || got != dir {
		t.Fatalf("at the top: got %q, %v", got, err)
	}
	if _, err = Checkout(filepath.Join(dir, "a"), ".github/ci/nothing"); err == nil {
		t.Fatal("found a file that is not there")
	}
}

func TestTestsRecurseAndReadDocs(t *testing.T) {
	dir := repo(t, map[string]string{
		".github/ci/qemutest/virt.t":        "# boots virt\nscript() {}\n",
		".github/ci/qemutest/maxion/regs.t": "# keep the regs:\n#\n# all of them\nscript() {}\n",
		".github/ci/qemutest/bare.t":        "script() {}\n# not a doc\n",
		".github/ci/qemutest/notes.txt":     "# not a test\n",
	})
	tests, err := Tests(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []Test{{"bare", ""}, {"maxion/regs", "keep the regs: all of them"}, {"virt", "boots virt"}}
	if !reflect.DeepEqual(tests, want) {
		t.Fatalf("got %+v, want %+v", tests, want)
	}
	if _, err := Tests(t.TempDir()); err == nil {
		t.Fatal("no error without a qemutest directory")
	}
}

func TestSelectByKernel(t *testing.T) {
	dir := fragments(t, "virt", "smp", "maxion/banks", "maxion/cpuwait", "maxion/smp", "rva20/smoke")
	for _, tt := range []struct {
		kernel string
		want   []string
	}{
		{"/k/9rva23", []string{"smp", "virt"}},
		{"/k/9other", []string{"smp", "virt"}},
		{"/k/9rva20", []string{"rva20/smoke"}},
		{"/k/9maxion", []string{"maxion/banks", "maxion/smp"}},
		{"/k/9maxioncpuwait", []string{"maxion/cpuwait"}},
	} {
		got, err := Select(dir, tt.kernel, nil)
		if err != nil || !reflect.DeepEqual(names(got), tt.want) {
			t.Errorf("%s: got %v, %v; want %v", tt.kernel, names(got), err, tt.want)
		}
	}
}

func TestSelectNamed(t *testing.T) {
	dir := fragments(t, "virt", "smp", "maxion/banks")
	got, err := Select(dir, "/k/9rva23", []string{"smp.t", "maxion/banks", "virt"})
	if err != nil || !reflect.DeepEqual(names(got), []string{"smp", "maxion/banks", "virt"}) {
		t.Fatalf("got %v, %v", names(got), err)
	}
	for _, n := range []string{"nothing", "../virt", "/etc/passwd", "maxion"} {
		if _, err := Select(dir, "/k/9rva23", []string{n}); err == nil {
			t.Errorf("selected %q", n)
		}
	}
}

func TestSelectWithoutTestsForTheKernel(t *testing.T) {
	dir := fragments(t, "virt")
	for _, k := range []string{"9rva20", "9maxion", "9maxioncpuwait"} {
		if _, err := Select(dir, "/k/"+k, nil); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s: %v", k, err)
		}
	}
	if _, err := Select(fragments(t, "maxion/smp"), "/k/9rva23", nil); err == nil {
		t.Error("the top directory has no tests but 9rva23 got some")
	}
}

// runner makes a checkout whose qemutest.sh is body, with a test named
// name, and a kernel.
func runner(t *testing.T, body string) (dir, kernel string) {
	dir = repo(t, map[string]string{
		".github/ci/qemutest.sh":    "#!/bin/sh\n" + body,
		".github/ci/qemutest/bad.t": "# bad\n",
		".github/ci/qemutest/ok.t":  "# ok\n",
	})
	kernel = filepath.Join(dir, "kernel")
	if err := os.WriteFile(kernel, []byte("kernel"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, kernel
}

func TestRunGivesTheScriptItsArguments(t *testing.T) {
	dir, kernel := runner(t, `echo "$@" >"$2/args"`+"\n")
	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0o755)
	if r := Run(context.Background(), dir, kernel, out, Test{Name: "maxion/smp"}); r.Err != nil || r.Name != "maxion/smp" {
		t.Fatalf("%+v", r)
	}
	b, _ := os.ReadFile(filepath.Join(out, "args"))
	if want := "-o " + out + " " + kernel + " maxion/smp\n"; string(b) != want {
		t.Fatalf("args %q, want %q", b, want)
	}
}

func TestRunReportsWhatTheScriptSaid(t *testing.T) {
	dir, kernel := runner(t, "echo dumpdtb failed >&2\nexit 1\n")
	r := Run(context.Background(), dir, kernel, filepath.Join(dir, "out"), Test{Name: "bad"})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "dumpdtb failed") || !strings.Contains(r.Err.Error(), "exit status 1") {
		t.Fatalf("%+v", r)
	}
	dir, kernel = runner(t, "exit 3\n")
	if r = Run(context.Background(), dir, kernel, dir, Test{Name: "bad"}); r.Err == nil || r.Err.Error() != "exit status 3" {
		t.Fatalf("%+v", r)
	}
}

func TestRunAllReportsInOrderAndLimitsJobs(t *testing.T) {
	// Each run notes how many have started and not finished.
	dir, kernel := runner(t, `d=$2
echo s >>"$d/s"
echo $(( $(wc -l <"$d/s") - $(cat "$d/f" 2>/dev/null | wc -l) )) >>"$d/live"
sleep 0.2
echo f >>"$d/f"
test $4 != bad
`)
	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0o755)
	tests := []Test{{Name: "ok"}, {Name: "bad"}, {Name: "ok"}, {Name: "ok"}}
	var order []string
	rs := RunAll(context.Background(), dir, kernel, out, tests, 2, func(r Result) { order = append(order, r.Name) })
	if got := strings.Join(order, " "); got != "ok bad ok ok" {
		t.Fatalf("reported %s", got)
	}
	if rs[0].Err != nil || rs[1].Err == nil || rs[2].Err != nil || rs[3].Err != nil {
		t.Fatalf("results %+v", rs)
	}
	b, _ := os.ReadFile(filepath.Join(out, "live"))
	live := strings.Fields(string(b))
	if len(live) != 4 {
		t.Fatalf("%d runs started, want 4", len(live))
	}
	for _, n := range live {
		if n != "1" && n != "2" {
			t.Fatalf("%s runs at once, with 2 jobs: %v", n, live)
		}
	}
	if rs := RunAll(context.Background(), dir, kernel, out, nil, 0, nil); len(rs) != 0 {
		t.Fatalf("results of no tests: %+v", rs)
	}
}

// alive reports whether the process runs: a zombie that nothing has
// reaped does not.
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// The state follows the command name, which ends at the last ')'.
	i := bytes.LastIndexByte(b, ')')
	return i < 0 || i+2 >= len(b) || b[i+2] != 'Z'
}

func TestCancelStopsTheScriptsChildren(t *testing.T) {
	dir, kernel := runner(t, `sleep 60 &
echo $! >"$2/child"
wait
`)
	out := filepath.Join(dir, "out")
	os.Mkdir(out, 0o755)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result)
	go func() { done <- Run(ctx, dir, kernel, out, Test{Name: "ok"}) }()
	var child int
	for i := 0; i < 200 && child == 0; i++ {
		if b, err := os.ReadFile(filepath.Join(out, "child")); err == nil {
			child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the script did not start")
	}
	cancel()
	r := <-done
	if !errors.Is(r.Err, context.Canceled) {
		t.Fatalf("result %+v", r)
	}
	for i := 0; i < 100; i++ {
		if !alive(child) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	syscall.Kill(child, syscall.SIGKILL)
	t.Fatal("the script's child outlived the cancellation")
}
