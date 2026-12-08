package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func TestMissingFileIsEmpty(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Jobs) != 0 || s.Get("x") != nil {
		t.Fatalf("%+v", s)
	}
}

func TestRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s, _ := Load(p)
	s.Put(&Job{Key: "run:1:1", RunID: 1, Attempt: 1, SHA: "abc", PR: 7, State: Queued, Created: t0})
	s.CommentsSince = t0
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	j := s2.Get("run:1:1")
	if j == nil || j.SHA != "abc" || j.PR != 7 || j.State != Queued || !j.Created.Equal(t0) || !s2.CommentsSince.Equal(t0) {
		t.Fatalf("%+v %v", j, s2.CommentsSince)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0600 {
		t.Errorf("mode %v", fi.Mode())
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Errorf("temp files left: %v", ents)
	}
}

func TestCorruptFileIsAnError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte("{not json"), 0600)
	if _, err := Load(p); err == nil {
		t.Fatal("loaded garbage")
	}
}

func TestPruneKeepsUnfinishedAndRecent(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "s"))
	s.Put(&Job{Key: "old-done", State: Done, Created: t0.Add(-40 * 24 * time.Hour)})
	s.Put(&Job{Key: "old-queued", State: Queued, Created: t0.Add(-40 * 24 * time.Hour)})
	s.Put(&Job{Key: "new-done", State: Done, Created: t0.Add(-time.Hour)})
	s.Put(&Job{Key: "old-recently-done", State: Skipped, Created: t0.Add(-40 * 24 * time.Hour), Finished: t0})
	s.Prune(t0, 30*24*time.Hour)
	if s.Get("old-done") != nil || s.Get("old-queued") == nil || s.Get("new-done") == nil || s.Get("old-recently-done") == nil {
		t.Fatalf("%v", s.Keys())
	}
}

func TestPendingIsOrderedOldestFirst(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "s"))
	s.Put(&Job{Key: "b", State: Queued, Created: t0.Add(time.Minute)})
	s.Put(&Job{Key: "a", State: Queued, Created: t0})
	s.Put(&Job{Key: "c", State: Done, Created: t0})
	s.Put(&Job{Key: "d", State: Running, Created: t0.Add(-time.Hour)})
	var got []string
	for _, j := range s.Pending() {
		got = append(got, j.Key)
	}
	if len(got) != 3 || got[0] != "d" || got[1] != "a" || got[2] != "b" {
		t.Fatalf("%v", got)
	}
}
