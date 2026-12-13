package bench

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSaveLoad(t *testing.T) {
	out := filepath.Join(t.TempDir(), "r.json")
	bs, _ := Select([]string{"sleep", "awkint"})
	var buf bytes.Buffer
	if err := Save(&buf, console(5*time.Second), bs, "maxion", "riscv64/9maxion", out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "maxion: riscv64 1000 ext wfi, 4 cpus\n") {
		t.Errorf("printed\n%s", buf.String())
	}
	r, err := Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if r.Target != "maxion" || r.Kernel != "riscv64/9maxion" || r.Date.IsZero() || r.NCPU != 4 || r.MHz() != 1000 || len(r.Results) != 3 {
		t.Errorf("%+v", r)
	}
	if a := r.Results[1]; a.Name != "awkint" || a.Mode != One || a.Seconds != 1.5 {
		t.Errorf("%+v", a)
	}
}

func TestSaveWrongOutput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "r.json")
	bs, _ := Select([]string{"awkfp"})
	lines := console(0)
	err := Save(&bytes.Buffer{}, lines, bs, "maxion", "k", out)
	if err == nil || !strings.HasPrefix(err.Error(), "awkfp: printed") {
		t.Errorf("%v", err)
	}
	// the results are kept, with the failure in them
	r, err := Load(out)
	if err != nil || r.Results[0].Err == "" {
		t.Errorf("%+v %v", r, err)
	}
	if err := Save(&bytes.Buffer{}, nil, bs, "maxion", "k", out); err == nil {
		t.Error("saved no lines")
	}
}

func TestLoadBad(t *testing.T) {
	d := t.TempDir()
	if _, err := Load(filepath.Join(d, "none.json")); err == nil {
		t.Error("loaded a missing file")
	}
	p := filepath.Join(d, "bad.json")
	os.WriteFile(p, []byte("{"), 0o644)
	if _, err := Load(p); err == nil || !strings.HasPrefix(err.Error(), p+": ") {
		t.Errorf("%v", err)
	}
}
