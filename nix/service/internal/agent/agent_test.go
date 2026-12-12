package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"bvflab/internal/board"
	"bvflab/internal/console"
)

var t0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func kernel(t *testing.T) []byte {
	b, err := os.ReadFile("../kernelimg/testdata/9bvf10.head")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const (
	idA = "aaaaaaaaaaaaaaaa"
	idB = "bbbbbbbbbbbbbbbb"
	idC = "cccccccccccccccc"
)

func spool(t *testing.T) *Spool { return &Spool{Dir: t.TempDir()} }

// framing is the length and sum a submission of b is sent with.
func framing(b []byte) string { return fmt.Sprintf(" %d %x", len(b), sha256.Sum256(b)) }

func TestSubmitValidatesAndIsIdempotent(t *testing.T) {
	s := spool(t)
	k := kernel(t)
	for _, id := range []string{"", "../x", "AAAAAAAAAAAAAAAA", "abc", "aaaaaaaaaaaaaaaa/.."} {
		if err := s.Submit(id, k, t0); err == nil {
			t.Errorf("accepted id %q", id)
		}
	}
	if err := s.Submit(idA, []byte(strings.Repeat("x", 100)), t0); err == nil {
		t.Error("accepted a non-kernel")
	}
	if err := s.Submit(idA, k, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Submit(idA, k, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(s.path(idA, "submitted")); !strings.HasPrefix(string(b), "2026-12-02T12:00:00") {
		t.Errorf("resubmission changed it: %s", b)
	}
}

func TestQueueOrderStatusAndCancel(t *testing.T) {
	s := spool(t)
	k := kernel(t)
	s.Submit(idB, k, t0)
	s.Submit(idA, k, t0.Add(time.Second))
	if st, _ := s.Status(idA); st.State != Queued || st.Position != 1 {
		t.Fatalf("%+v", st)
	}
	if st, _ := s.Status("cccccccccccccccc"); st.State != Unknown {
		t.Fatalf("%+v", st)
	}
	j, err := s.Next()
	if err != nil || j.ID != idB || !bytes.Equal(j.Kernel, k) || j.SHA != "" || j.Userland != "" {
		t.Fatalf("%+v %v", j, err)
	}
	if st, _ := s.Status(idB); st.State != Running {
		t.Fatalf("%+v", st)
	}
	s.Cancel(idB)
	if st, _ := s.Status(idB); st.State != Running {
		t.Fatalf("cancelled a running job: %+v", st)
	}
	s.Cancel(idA)
	if st, _ := s.Status(idA); st.State != Cancelled {
		t.Fatalf("%+v", st)
	}
	if j, _ := s.Next(); j.ID != "" {
		t.Fatalf("next %q", j.ID)
	}
	rep := board.Report{Result: console.Result{Verdict: console.Pass, Reason: "ok"}, Healthy: true}
	s.Finish(idB, rep, nil)
	st, _ := s.Status(idB)
	if st.State != Done || st.Report == nil || st.Report.Verdict != console.Pass || st.Error != "" {
		t.Fatalf("%+v", st)
	}
	if exists(s.path(idB, "kernel")) {
		t.Error("kernel kept")
	}
}

const sha = "e347136fba69c94fadcade4ead3b70a0f3ed7b24"

func TestUserlandJobs(t *testing.T) {
	s := spool(t)
	k := kernel(t)
	for _, sub := range []Submission{
		{Kernel: k, SHA: sha},
		{Kernel: k, Userland: []byte("U")},
		{Kernel: k, SHA: "e347136f", Userland: []byte("U")},
		{Kernel: k, SHA: "../../../../etc/passwd/../../../x", Userland: []byte("U")},
		{Kernel: k, Script: []byte("echo")},
		{Kernel: k, SHA: sha, Userland: []byte("U"), Script: make([]byte, MaxScript+1)},
	} {
		if err := s.SubmitJob(idA, sub, t0); err == nil {
			t.Errorf("accepted %q %q", sub.SHA, sub.Userland)
		}
	}
	if err := s.SubmitJob(idA, Submission{Kernel: k, SHA: sha, Userland: []byte("U")}, t0); err != nil {
		t.Fatal(err)
	}
	j, err := s.Next()
	if err != nil || j.SHA != sha || j.Userland == "" {
		t.Fatalf("%+v %v", j, err)
	}
	if b, _ := os.ReadFile(j.Userland); string(b) != "U" {
		t.Fatalf("%q", b)
	}
	if j.Script != "" {
		t.Errorf("script %q", j.Script)
	}
	s.Finish(idA, board.Report{}, nil)
	if exists(j.Userland) {
		t.Error("userland kept")
	}

	if err := s.SubmitJob(idB, Submission{Kernel: k, SHA: sha, Userland: []byte("U"), Script: []byte("echo hi\n")}, t0); err != nil {
		t.Fatal(err)
	}
	j, err = s.Next()
	if err != nil || j.Script == "" {
		t.Fatalf("%+v %v", j, err)
	}
	if b, _ := os.ReadFile(j.Script); string(b) != "echo hi\n" {
		t.Fatalf("%q", b)
	}
	s.Finish(idB, board.Report{}, nil)
	if exists(j.Script) {
		t.Error("script kept")
	}
}

func TestServeUserlandSubmission(t *testing.T) {
	s := spool(t)
	k := kernel(t)
	var in bytes.Buffer
	WriteSubmission(&in, Submission{Kernel: k, Userland: []byte("U")})
	var out bytes.Buffer
	if err := Serve(s, "submit "+idA+" "+sha+framing(in.Bytes()), &in, &out, t0); err != nil || out.String() != "ok\n" {
		t.Fatalf("%q %v", out.String(), err)
	}
	if j, _ := s.Next(); j.SHA != sha || j.Script != "" {
		t.Fatalf("%+v", j)
	}
	// with a script
	in.Reset()
	WriteSubmission(&in, Submission{Kernel: k, Userland: []byte("U"), Script: []byte("echo hi\n")})
	if err := Serve(s, "submit "+idC+" "+sha+framing(in.Bytes()), &in, &out, t0); err != nil {
		t.Fatal(err)
	}
	s.Finish(idA, board.Report{}, nil)
	if j, _ := s.Next(); j.ID != idC || j.Script == "" {
		t.Fatalf("%+v", j)
	} else if b, _ := os.ReadFile(j.Script); string(b) != "echo hi\n" {
		t.Fatalf("%q", b)
	}
	// a bare kernel is not a submission with a commit
	if err := Serve(s, "submit "+idB+" "+sha+framing(k), bytes.NewReader(k), &out, t0); err == nil {
		t.Error("accepted a kernel without a userland")
	}
	if err := Serve(s, "submit "+idB+" "+sha+framing(k)+" x", bytes.NewReader(k), &out, t0); err == nil {
		t.Error("accepted extra arguments")
	}
}

// A submission that is not what the sender framed is refused whole:
// an ssh connection that dies mid-transfer looks like a clean EOF.
func TestServeRefusesWhatIsNotFramed(t *testing.T) {
	k := kernel(t)
	// a kernel that is more than its header, cut after the header
	full := append(bytes.Clone(k), make([]byte, 4096)...)
	var tarball bytes.Buffer
	WriteSubmission(&tarball, Submission{Kernel: full, Userland: []byte("U")})
	tarFrame := framing(tarball.Bytes())
	corrupt := bytes.Clone(full)
	corrupt[len(corrupt)-1] ^= 1
	for _, tt := range []struct {
		name, cmd string
		in        []byte
		err       string
	}{
		{"truncated kernel", "submit " + idA + framing(full), full[:len(k)], "bytes, want"},
		{"truncated userland", "submit " + idA + " " + sha + tarFrame, tarball.Bytes()[:tarball.Len()-1000], "bytes, want"},
		{"extra bytes", "submit " + idA + framing(k), append(bytes.Clone(k), 0), "bytes, want"},
		{"corrupt kernel", "submit " + idA + framing(full), corrupt, "wrong sha-256"},
		{"no frame", "submit " + idA, full, "refused"},
		{"bad length", "submit " + idA + " x " + fmt.Sprintf("%x", sha256.Sum256(full)), full, "bad length"},
		{"negative length", "submit " + idA + " -1 " + fmt.Sprintf("%x", sha256.Sum256(full)), full, "bad length"},
		{"huge length", fmt.Sprintf("submit %s %d %x", idA, MaxKernel+1, sha256.Sum256(full)), full, "bad length"},
		{"bad sum", "submit " + idA + " 1 abc", full, "bad sha-256"},
	} {
		s := spool(t)
		var out bytes.Buffer
		err := Serve(s, tt.cmd, bytes.NewReader(tt.in), &out, t0)
		if err == nil || !strings.Contains(err.Error(), tt.err) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.err)
		}
		if exists(s.path(idA)) || out.Len() != 0 {
			t.Errorf("%s: queued, or said %q", tt.name, out.String())
		}
	}
	// and the whole of it is accepted
	s := spool(t)
	var out bytes.Buffer
	if err := Serve(s, "submit "+idA+framing(full), bytes.NewReader(full), &out, t0); err != nil || out.String() != "ok\n" {
		t.Fatalf("%q %v", out.String(), err)
	}
	if j, err := s.Next(); err != nil || j.ID != idA || len(j.Kernel) != len(full) {
		t.Fatalf("%+v %v", j, err)
	}
}

func TestInterruptedAndPrune(t *testing.T) {
	s := spool(t)
	s.Submit(idA, kernel(t), t0)
	s.Next()
	if n, err := s.Interrupted(); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if st, _ := s.Status(idA); st.State != Done || !strings.Contains(st.Error, "agent stopped") {
		t.Fatalf("%+v", st)
	}
	s.Prune(time.Now().Add(time.Hour), 2*time.Hour)
	if !exists(s.path(idA)) {
		t.Fatal("pruned too early")
	}
	s.Prune(time.Now().Add(3*time.Hour), 2*time.Hour)
	if exists(s.path(idA)) {
		t.Fatal("not pruned")
	}
}

func TestServe(t *testing.T) {
	s := spool(t)
	k := kernel(t)
	serve := func(cmd string, in []byte) (string, error) {
		var out bytes.Buffer
		err := Serve(s, cmd, bytes.NewReader(in), &out, t0)
		return out.String(), err
	}
	for _, cmd := range []string{"", "rm -rf /", "submit", "status a b", "health x", "submit ../../x", "raw ../lock"} {
		if out, err := serve(cmd, k); err == nil {
			t.Errorf("%q accepted: %q", cmd, out)
		}
	}
	if out, err := serve("submit "+idA+framing(k), k); err != nil || out != "ok\n" {
		t.Fatalf("%q %v", out, err)
	}
	big := append(bytes.Clone(k), make([]byte, MaxKernel)...)
	if _, err := serve("submit "+idB+framing(big), big); err == nil {
		t.Error("accepted an oversized kernel")
	}
	out, _ := serve("status "+idA, nil)
	var st Status
	if json.Unmarshal([]byte(out), &st) != nil || st.State != Queued {
		t.Fatalf("%q", out)
	}
	out, _ = serve("health", nil)
	var h Health
	if json.Unmarshal([]byte(out), &h) != nil || h.State != Unknown || h.Queue != 1 {
		t.Fatalf("%q", out)
	}
	os.WriteFile(s.RawPath(idA), []byte("RAW"), 0640)
	if out, _ := serve("raw "+idA, nil); out != "RAW" {
		t.Fatalf("%q", out)
	}
	if out, err := serve("cancel "+idA, nil); err != nil || out != "ok\n" {
		t.Fatalf("%q %v", out, err)
	}
}

type fakeBoard struct {
	mu        sync.Mutex
	report    board.Report
	err       error
	jobs      []board.Job
	recovered int
	recoverOK bool
	gate      chan struct{} // if set, Run waits for it
}

func (b *fakeBoard) Run(ctx context.Context, j board.Job) (board.Report, error) {
	if b.gate != nil {
		select {
		case <-b.gate:
		case <-ctx.Done():
			return board.Report{}, ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.jobs = append(b.jobs, j)
	j.RawLog.Write([]byte("console " + j.Nonce))
	return b.report, b.err
}

func (b *fakeBoard) Recover(ctx context.Context) (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.recovered++
	if b.recoverOK {
		return true, ""
	}
	return false, "no login"
}

func passing() board.Report {
	return board.Report{Result: console.Result{Verdict: console.Pass, Stage: console.StageKernel, Reason: "printed bootargs"},
		Lines: []console.Line{{At: time.Second, Text: "bootargs is"}}, Healthy: true}
}

func newAgent(t *testing.T, up bool) (*Agent, *fakeBoard, *time.Time) {
	clock := t0
	b := &fakeBoard{report: passing(), recoverOK: true}
	a := &Agent{Spool: spool(t), Board: b, Poll: time.Millisecond, BrokenDelay: 10 * time.Minute, Keep: time.Hour,
		Now: func() time.Time { return clock }}
	a.Check = func(context.Context) error {
		if up {
			return nil
		}
		return errors.New("no route")
	}
	return a, b, &clock
}

func TestAgentRunsJobsAndKeepsTheirConsole(t *testing.T) {
	a, b, _ := newAgent(t, true)
	ctx := context.Background()
	a.Start(ctx)
	if h, _ := a.Spool.Health(); h.State != "ok" {
		t.Fatalf("%+v", h)
	}
	a.Spool.Submit(idA, kernel(t), t0)
	if !a.Step(ctx) || len(b.jobs) != 1 || b.jobs[0].Nonce != idA || b.recovered != 0 {
		t.Fatalf("%d jobs %d recoveries", len(b.jobs), b.recovered)
	}
	st, _ := a.Spool.Status(idA)
	if st.State != Done || st.Report.Verdict != console.Pass {
		t.Fatalf("%+v", st)
	}
	if raw, _ := os.ReadFile(a.Spool.RawPath(idA)); string(raw) != "console "+idA {
		t.Fatalf("raw %q", raw)
	}
	if a.Step(ctx) {
		t.Fatal("did something with nothing to do")
	}
}

func TestAgentRecoversAtStartIfTheBoardIsNotUp(t *testing.T) {
	a, b, _ := newAgent(t, false)
	ctx := context.Background()
	a.Start(ctx)
	if h, _ := a.Spool.Health(); h.State != "recovering" {
		t.Fatalf("%+v", h)
	}
	a.Spool.Submit(idA, kernel(t), t0)
	a.Step(ctx)
	if b.recovered != 1 || len(b.jobs) != 0 {
		t.Fatalf("%d recoveries %d jobs", b.recovered, len(b.jobs))
	}
	if h, _ := a.Spool.Health(); h.State != "ok" {
		t.Fatalf("%+v", h)
	}
	a.Step(ctx)
	if len(b.jobs) != 1 {
		t.Fatal("job did not run after recovery")
	}
}

func TestAgentFinishesInterruptedJobsAndRecovers(t *testing.T) {
	a, b, _ := newAgent(t, true)
	a.Spool.Submit(idA, kernel(t), t0)
	a.Spool.Next()
	a.Start(context.Background())
	a.Step(context.Background())
	if st, _ := a.Spool.Status(idA); st.State != Done || st.Error == "" || b.recovered != 1 {
		t.Fatalf("%+v, %d recoveries", st, b.recovered)
	}
}

func TestAgentAfterAnUnhealthyJob(t *testing.T) {
	a, b, clock := newAgent(t, true)
	ctx := context.Background()
	a.Start(ctx)
	b.report.Healthy, b.report.Health = false, "no login"
	b.recoverOK = false
	a.Spool.Submit(idA, kernel(t), t0)
	a.Spool.Submit(idB, kernel(t), t0.Add(time.Second))
	a.Step(ctx)
	if h, _ := a.Spool.Health(); h.State != "recovering" {
		t.Fatalf("%+v", h)
	}
	a.Step(ctx)
	if h, _ := a.Spool.Health(); h.State != "broken" || h.Reason != "no login" || h.Queue != 1 {
		t.Fatalf("%+v", h)
	}
	*clock = clock.Add(5 * time.Minute)
	a.Step(ctx)
	if b.recovered != 1 || len(b.jobs) != 1 {
		t.Fatalf("%d recoveries %d jobs: broken board retried too soon", b.recovered, len(b.jobs))
	}
	b.recoverOK = true
	*clock = clock.Add(6 * time.Minute)
	a.Step(ctx)
	a.Step(ctx)
	if b.recovered != 2 || len(b.jobs) != 2 {
		t.Fatalf("%d recoveries %d jobs", b.recovered, len(b.jobs))
	}
}

func TestAgentBoardErrorIsReportedAndRecovered(t *testing.T) {
	a, b, _ := newAgent(t, true)
	ctx := context.Background()
	a.Start(ctx)
	b.err = errors.New("board stage: no route to host")
	a.Spool.Submit(idA, kernel(t), t0)
	a.Step(ctx)
	if st, _ := a.Spool.Status(idA); st.Error != "board stage: no route to host" {
		t.Fatalf("%+v", st)
	}
	a.Step(ctx)
	if b.recovered != 1 {
		t.Fatal("no recovery after a board error")
	}
}

// local runs agent commands in-process; fail makes calls fail.
type local struct {
	s     *Spool
	mu    sync.Mutex
	fail  func(args []string) bool
	calls []string
}

func (l *local) RunRetry(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	l.mu.Lock()
	l.calls = append(l.calls, strings.Join(args, " "))
	fail := l.fail != nil && l.fail(args)
	l.mu.Unlock()
	if fail {
		return nil, errors.New("exit status 255: connection closed")
	}
	var out bytes.Buffer
	err := Serve(l.s, strings.Join(args, " "), bytes.NewReader(stdin), &out, time.Now())
	return out.Bytes(), err
}

func runAgent(t *testing.T, a *Agent) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		a.Run(ctx)
		close(done)
	}()
	return func() {
		cancel()
		<-done
	}
}

func TestClientEndToEndThroughAFlakyConnection(t *testing.T) {
	a, b, _ := newAgent(t, true)
	a.Now = time.Now
	stop := runAgent(t, a)
	defer stop()
	n := 0
	l := &local{s: a.Spool, fail: func(args []string) bool {
		n++
		return args[0] == "status" && n%2 == 0
	}}
	c := &Client{Remote: l, Poll: time.Millisecond, Timeout: 10 * time.Second, HealthWait: time.Second}
	var raw bytes.Buffer
	rep, err := c.Run(context.Background(), board.Job{Nonce: idA, Kernel: kernel(t), RawLog: &raw})
	if err != nil || rep.Verdict != console.Pass || rep.Lines[0].Text != "bootargs is" || !rep.Healthy {
		t.Fatalf("%+v %v", rep, err)
	}
	if raw.String() != "console "+idA {
		t.Fatalf("raw %q", raw.String())
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.jobs) != 1 {
		t.Fatalf("%d boots", len(b.jobs))
	}
}

func TestClientReportsAgentErrors(t *testing.T) {
	a, b, _ := newAgent(t, true)
	a.Now = time.Now
	b.err = errors.New("board stage: full")
	stop := runAgent(t, a)
	defer stop()
	c := &Client{Remote: &local{s: a.Spool}, Poll: time.Millisecond, Timeout: 10 * time.Second}
	if _, err := c.Run(context.Background(), board.Job{Nonce: idA, Kernel: kernel(t)}); err == nil || err.Error() != "board stage: full" {
		t.Fatal(err)
	}
	if _, err := c.Run(context.Background(), board.Job{Nonce: idB, Kernel: []byte("junk")}); err == nil || !strings.Contains(err.Error(), "submit") {
		t.Fatal(err)
	}
}

func TestClientTimeoutAndCancelDropTheQueuedJob(t *testing.T) {
	s := spool(t) // no agent runs it
	l := &local{s: s}
	c := &Client{Remote: l, Poll: time.Millisecond, Timeout: 50 * time.Millisecond}
	_, err := c.Run(context.Background(), board.Job{Nonce: idA, Kernel: kernel(t)})
	if err == nil || !strings.Contains(err.Error(), "within") {
		t.Fatal(err)
	}
	if st, _ := s.Status(idA); st.State != Cancelled {
		t.Fatalf("%+v", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	c.Timeout = time.Minute
	if _, err := c.Run(ctx, board.Job{Nonce: idB, Kernel: kernel(t)}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if st, _ := s.Status(idB); st.State != Cancelled {
		t.Fatalf("%+v", st)
	}
}

func TestClientRecoverWaitsForTheAgent(t *testing.T) {
	s := spool(t)
	c := &Client{Remote: &local{s: s}, Poll: time.Millisecond, HealthWait: 50 * time.Millisecond}
	s.SetHealth(Health{State: "recovering"})
	if ok, why := c.Recover(context.Background()); ok || why != "board recovering" {
		t.Fatal(ok, why)
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		s.SetHealth(Health{State: "ok"})
	}()
	c.HealthWait = 5 * time.Second
	if ok, why := c.Recover(context.Background()); !ok {
		t.Fatal(why)
	}
	s.SetHealth(Health{State: "broken", Reason: "no login"})
	if ok, why := c.Recover(context.Background()); ok || why != "no login" {
		t.Fatal(ok, why)
	}
}

func TestClientSubmitsUserlandJobs(t *testing.T) {
	a, b, _ := newAgent(t, true)
	a.Now = time.Now
	fr := &fakeRoots{}
	a.Userland = &Userland{Roots: fr}
	stop := runAgent(t, a)
	defer stop()
	c := &Client{Remote: &local{s: a.Spool}, Poll: time.Millisecond, Timeout: 10 * time.Second}
	rep, err := c.Run(context.Background(), board.Job{Nonce: idA, Kernel: kernel(t), SHA: sha, Userland: []byte("U")})
	if err != nil || rep.Verdict != console.Pass {
		t.Fatalf("%+v %v", rep, err)
	}
	rep, err = c.Run(context.Background(), board.Job{Nonce: idB, Kernel: kernel(t), SHA: sha, Userland: []byte("U"), Script: []byte("bench")})
	if err != nil || rep.Verdict != console.Pass {
		t.Fatalf("%+v %v", rep, err)
	}
	if len(fr.jobs) != 2 || fr.jobs[0] != idA+" "+sha+" U" || fr.jobs[1] != idB+" "+sha+" U script bench" {
		t.Fatalf("roots %q", fr.jobs)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.jobs) != 2 || b.jobs[0].Pass == nil {
		t.Fatalf("%+v", b.jobs)
	}
}
