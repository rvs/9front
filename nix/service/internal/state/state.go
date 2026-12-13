// Package state remembers jobs across restarts, so that a run is
// tested once and a job interrupted by a restart is finished.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type JobState string

const (
	Queued     JobState = "queued"
	Running    JobState = "running"
	Done       JobState = "done"
	Skipped    JobState = "skipped"    // nothing to test, or tested elsewhere
	Superseded JobState = "superseded" // a newer run of the branch came first
)

type Job struct {
	Key        string    `json:"key"` // run:<id>:<attempt> or retest:<comment id>
	RunID      int64     `json:"run_id"`
	Attempt    int       `json:"attempt"`
	SHA        string    `json:"sha"`
	Branch     string    `json:"branch"`
	HeadRepo   string    `json:"head_repo"`
	Event      string    `json:"event"`
	PR         int       `json:"pr,omitempty"`
	RunURL     string    `json:"run_url,omitempty"`
	Comment    int64     `json:"comment,omitempty"` // the retest request
	Group      string    `json:"group"`             // jobs in a group supersede each other
	Created    time.Time `json:"created"`
	CheckRunID int64     `json:"check_run_id,omitempty"`
	Artifact   string    `json:"artifact,omitempty"` // the build artifact kept for the job
	State      JobState  `json:"state"`
	Tries      int       `json:"tries,omitempty"`
	Verdict    string    `json:"verdict,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Started    time.Time `json:"started,omitzero"`
	Finished   time.Time `json:"finished,omitzero"`
}

func (j *Job) Pending() bool { return j.State == Queued || j.State == Running }

type State struct {
	path          string
	Jobs          map[string]*Job `json:"jobs"`
	CommentsSince time.Time       `json:"comments_since,omitzero"`
}

// Load reads the state at path; a missing file is an empty state.
func Load(path string) (*State, error) {
	s := &State{path: path, Jobs: map[string]*Job{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("state %s: %w", path, err)
	}
	if s.Jobs == nil {
		s.Jobs = map[string]*Job{}
	}
	return s, nil
}

// Save writes the state atomically.
func (s *State) Save() error {
	b, err := json.MarshalIndent(s, "", "\t")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".state.*")
	if err != nil {
		return err
	}
	_, werr := f.Write(append(b, '\n'))
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), s.path); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}

func (s *State) Get(key string) *Job { return s.Jobs[key] }
func (s *State) Put(j *Job)          { s.Jobs[j.Key] = j }

func (s *State) Keys() []string {
	var k []string
	for key := range s.Jobs {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

// Pending returns queued and running jobs, running first, then oldest first.
func (s *State) Pending() []*Job {
	var p []*Job
	for _, j := range s.Jobs {
		if j.Pending() {
			p = append(p, j)
		}
	}
	sort.Slice(p, func(a, b int) bool {
		if (p[a].State == Running) != (p[b].State == Running) {
			return p[a].State == Running
		}
		if !p[a].Created.Equal(p[b].Created) {
			return p[a].Created.Before(p[b].Created)
		}
		return p[a].Key < p[b].Key
	})
	return p
}

// Prune forgets finished jobs created and finished more than keep
// before now.
func (s *State) Prune(now time.Time, keep time.Duration) {
	for k, j := range s.Jobs {
		last := j.Created
		if j.Finished.After(last) {
			last = j.Finished
		}
		if !j.Pending() && now.Sub(last) > keep {
			delete(s.Jobs, k)
		}
	}
}
