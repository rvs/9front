// Package agent runs boot jobs next to the board for a controller
// elsewhere.  The controller submits kernels and collects reports over
// ssh; the agent keeps both in a spool directory, so neither side
// depends on the connection between them lasting a whole job.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
	"time"

	"bvflab/internal/board"
	"bvflab/internal/kernelimg"
)

const (
	Unknown   = "unknown"
	Queued    = "queued"
	Running   = "running"
	Done      = "done"
	Cancelled = "cancelled"
)

// MaxKernel, MaxUserland and MaxScript bound a submission.
const (
	MaxKernel   = 32 << 20
	MaxUserland = 512 << 20
	MaxScript   = 64 << 10
)

var (
	reID  = regexp.MustCompile(`^[0-9a-f]{16,64}$`)
	reSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Submission is what the controller sends for a job: a kernel and,
// for userland tests, the commit and its gzipped userland tarball.
type Submission struct {
	Kernel   []byte
	SHA      string
	Userland []byte
	// Script, if not nil, is an rc script the booted system runs
	// instead of the agent's tests.
	Script []byte
}

// Job is a spooled job taken to run.
type Job struct {
	ID       string
	Kernel   []byte
	SHA      string // empty for a kernel-only job
	Userland string // path of the userland tarball
	Script   string // path of the test script, if any
}

type Status struct {
	State    string        `json:"state"`
	Position int           `json:"position,omitempty"` // jobs ahead, when queued
	Report   *board.Report `json:"report,omitempty"`
	Error    string        `json:"error,omitempty"` // the job could not be run
}

type Health struct {
	State  string    `json:"state"` // ok, recovering, broken or unknown
	Reason string    `json:"reason,omitempty"`
	Since  time.Time `json:"since"`
	Queue  int       `json:"queue"`
}

// Spool holds one directory per job, named by its ID:
//
//	submitted	time of submission
//	kernel		until the job ends
//	sha		the commit, for userland tests
//	userland.tar.gz	its userland, until the job ends
//	test.rc		the script it runs instead of the tests, if any, until the job ends
//	running		while it runs
//	result		its Status when done or cancelled
//	raw		console bytes
type Spool struct {
	Dir string
}

func checkID(id string) error {
	if !reID.MatchString(id) {
		return fmt.Errorf("bad job id %q", id)
	}
	return nil
}

func (s *Spool) path(elem ...string) string {
	return filepath.Join(append([]string{s.Dir}, elem...)...)
}

// lock serializes changes between the agent and ssh sessions.
func (s *Spool) lock() (func(), error) {
	f, err := os.OpenFile(s.path("lock"), os.O_CREATE|os.O_RDWR, 0640)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Submit queues a kernel-only job.
func (s *Spool) Submit(id string, kernel []byte, now time.Time) error {
	return s.SubmitJob(id, Submission{Kernel: kernel}, now)
}

// SubmitJob queues a job; submitting an ID again changes nothing.
func (s *Spool) SubmitJob(id string, sub Submission, now time.Time) error {
	if err := checkID(id); err != nil {
		return err
	}
	if len(sub.Kernel) > MaxKernel {
		return fmt.Errorf("kernel of %d bytes is over %d", len(sub.Kernel), MaxKernel)
	}
	if err := kernelimg.Validate(sub.Kernel); err != nil {
		return err
	}
	if (sub.SHA == "") != (sub.Userland == nil) {
		return errors.New("a userland job needs both a commit and a userland")
	}
	if sub.SHA != "" && !reSHA.MatchString(sub.SHA) {
		return fmt.Errorf("bad commit %q", sub.SHA)
	}
	if len(sub.Userland) > MaxUserland {
		return fmt.Errorf("userland of %d bytes is over %d", len(sub.Userland), MaxUserland)
	}
	if sub.Script != nil && sub.SHA == "" {
		return errors.New("a test script needs a userland")
	}
	if len(sub.Script) > MaxScript {
		return fmt.Errorf("test script of %d bytes is over %d", len(sub.Script), MaxScript)
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if exists(s.path(id)) {
		return nil
	}
	tmp := s.path(".new-" + id)
	os.RemoveAll(tmp)
	if err := os.Mkdir(tmp, 0750); err != nil {
		return err
	}
	err = errors.Join(
		os.WriteFile(filepath.Join(tmp, "kernel"), sub.Kernel, 0640),
		os.WriteFile(filepath.Join(tmp, "submitted"), []byte(now.UTC().Format(time.RFC3339Nano)), 0640))
	if err == nil && sub.SHA != "" {
		err = errors.Join(
			os.WriteFile(filepath.Join(tmp, "userland.tar.gz"), sub.Userland, 0640),
			os.WriteFile(filepath.Join(tmp, "sha"), []byte(sub.SHA), 0640))
	}
	if err == nil && sub.Script != nil {
		err = os.WriteFile(filepath.Join(tmp, "test.rc"), sub.Script, 0640)
	}
	if err == nil {
		err = os.Rename(tmp, s.path(id))
	}
	if err != nil {
		os.RemoveAll(tmp)
	}
	return err
}

type entry struct {
	id        string
	submitted time.Time
}

// queued lists queued jobs, oldest first.
func (s *Spool) queued() ([]entry, error) {
	ents, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	var q []entry
	for _, e := range ents {
		id := e.Name()
		if !e.IsDir() || checkID(id) != nil || s.state(id) != Queued {
			continue
		}
		b, _ := os.ReadFile(s.path(id, "submitted"))
		t, _ := time.Parse(time.RFC3339Nano, string(b))
		q = append(q, entry{id, t})
	}
	sort.Slice(q, func(a, b int) bool {
		if !q[a].submitted.Equal(q[b].submitted) {
			return q[a].submitted.Before(q[b].submitted)
		}
		return q[a].id < q[b].id
	})
	return q, nil
}

func (s *Spool) state(id string) string {
	switch {
	case !exists(s.path(id)):
		return Unknown
	case exists(s.path(id, "result")):
		var st Status
		b, _ := os.ReadFile(s.path(id, "result"))
		if json.Unmarshal(b, &st) != nil {
			return Done
		}
		return st.State
	case exists(s.path(id, "running")):
		return Running
	}
	return Queued
}

func (s *Spool) Status(id string) (Status, error) {
	if err := checkID(id); err != nil {
		return Status{}, err
	}
	unlock, err := s.lock()
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	st := Status{State: s.state(id)}
	switch st.State {
	case Done, Cancelled:
		b, err := os.ReadFile(s.path(id, "result"))
		if err != nil {
			return Status{}, err
		}
		err = json.Unmarshal(b, &st)
		return st, err
	case Queued:
		q, err := s.queued()
		if err != nil {
			return Status{}, err
		}
		for i, e := range q {
			if e.id == id {
				st.Position = i
			}
		}
	}
	return st, nil
}

// Cancel drops a queued job; a running or finished one is left alone.
func (s *Spool) Cancel(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if s.state(id) != Queued {
		return nil
	}
	s.dropInputs(id)
	return s.writeResult(id, Status{State: Cancelled})
}

func (s *Spool) writeResult(id string, st Status) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(s.path(id, "result"), b)
}

func (s *Spool) dropInputs(id string) {
	os.Remove(s.path(id, "kernel"))
	os.Remove(s.path(id, "userland.tar.gz"))
	os.Remove(s.path(id, "test.rc"))
}

// Next marks the oldest queued job running and returns it; with none
// queued its ID is empty.
func (s *Spool) Next() (Job, error) {
	unlock, err := s.lock()
	if err != nil {
		return Job{}, err
	}
	defer unlock()
	q, err := s.queued()
	if err != nil || len(q) == 0 {
		return Job{}, err
	}
	j := Job{ID: q[0].id}
	if j.Kernel, err = os.ReadFile(s.path(j.ID, "kernel")); err != nil {
		return Job{}, err
	}
	if sha, err := os.ReadFile(s.path(j.ID, "sha")); err == nil {
		j.SHA, j.Userland = string(sha), s.path(j.ID, "userland.tar.gz")
		if exists(s.path(j.ID, "test.rc")) {
			j.Script = s.path(j.ID, "test.rc")
		}
	}
	if err := os.WriteFile(s.path(j.ID, "running"), nil, 0640); err != nil {
		return Job{}, err
	}
	return j, nil
}

// Finish records a running job's outcome.
func (s *Spool) Finish(id string, rep board.Report, runErr error) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	st := Status{State: Done, Report: &rep}
	if runErr != nil {
		st.Error = runErr.Error()
	}
	s.dropInputs(id)
	return s.writeResult(id, st)
}

// Interrupted finishes jobs left running by an agent that stopped,
// and returns how many there were.
func (s *Spool) Interrupted() (int, error) {
	ents, err := os.ReadDir(s.Dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range ents {
		if checkID(e.Name()) == nil && s.state(e.Name()) == Running {
			n++
			if err := s.Finish(e.Name(), board.Report{}, errors.New("the lab agent stopped during the job")); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

func (s *Spool) RawPath(id string) string { return s.path(id, "raw") }

// Prune removes jobs that ended more than keep before now.
func (s *Spool) Prune(now time.Time, keep time.Duration) {
	ents, _ := os.ReadDir(s.Dir)
	for _, e := range ents {
		fi, err := os.Stat(s.path(e.Name(), "result"))
		if checkID(e.Name()) == nil && err == nil && now.Sub(fi.ModTime()) > keep {
			os.RemoveAll(s.path(e.Name()))
		}
	}
}

func (s *Spool) SetHealth(h Health) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return writeAtomic(s.path("health"), b)
}

func (s *Spool) Health() (Health, error) {
	h := Health{State: Unknown}
	b, err := os.ReadFile(s.path("health"))
	if err != nil && !os.IsNotExist(err) {
		return h, err
	}
	if err == nil {
		if err := json.Unmarshal(b, &h); err != nil {
			return h, err
		}
	}
	unlock, err := s.lock()
	if err != nil {
		return h, err
	}
	defer unlock()
	q, err := s.queued()
	h.Queue = len(q)
	return h, err
}
