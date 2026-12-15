package boot

import (
	"strings"
	"testing"

	"nixy/internal/expect"
)

func testChecks() []Check {
	return []Check{
		{Name: "boot", Script: func(c *expect.C) {
			c.Want("bootargs is ")
			c.Send("!rc")
			c.Want("% ")
		}},
		{Name: "echo", Script: func(c *expect.C) { c.Send("echo"); c.Want("% ") }},
		{Name: "silent", Script: func(c *expect.C) { c.Fatalf("no answer") }},
		{Name: "after", Script: func(c *expect.C) { c.Send("after"); c.Want("% ") }},
	}
}

func TestRunChecksStopsAtTheFirstFailure(t *testing.T) {
	m := newTypist()
	var log strings.Builder
	var reported []string
	rs, err := RunChecks(t.Context(), m, Job{}, testChecks(), &log, func(r Result) {
		reported = append(reported, r.Name)
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs {
		v := "pass"
		switch {
		case r.Err == ErrNotRun:
			v = "not run"
		case r.Err != nil:
			v = "fail"
		}
		got = append(got, r.Name+" "+v)
	}
	if want := "boot pass, echo pass, silent fail, after not run"; strings.Join(got, ", ") != want {
		t.Errorf("results %s, want %s", strings.Join(got, ", "), want)
	}
	if strings.Join(reported, " ") != "boot echo silent after" {
		t.Errorf("reported %v", reported)
	}
	if strings.Join(m.typed, "|") != "!rc|echo" {
		t.Errorf("typed %q", m.typed)
	}
	for _, w := range []string{"OpenSBI v1", "[check echo: PASS]", "[check silent: FAIL: no answer]"} {
		if !strings.Contains(log.String(), w) {
			t.Errorf("log has no %q: %q", w, log.String())
		}
	}
	if strings.Contains(log.String(), "[check after") {
		t.Errorf("a check not run is in the log: %q", log.String())
	}
	if c := m.got(); c != "prepare start stop close" {
		t.Errorf("calls %q", c)
	}
}

func TestSelectChecksKeepsTheBoot(t *testing.T) {
	all := testChecks()
	r, err := SelectChecks(all, []string{"after", "boot", "echo"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range r {
		got = append(got, c.Name)
	}
	if strings.Join(got, " ") != "boot after echo" {
		t.Errorf("selected %v", got)
	}
	if r, _ := SelectChecks(all, nil); len(r) != len(all) {
		t.Errorf("none named selected %d", len(r))
	}
	if _, err := SelectChecks(all, []string{"nonesuch"}); err == nil {
		t.Error("a check that is not there was selected")
	}
}
