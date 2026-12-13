package executor

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	for _, tt := range []struct {
		name string
		r    Report
		bad  bool
	}{
		{"pass", Report{Verdict: Pass}, false},
		{"fail", Report{Verdict: Fail, Reason: "panic"}, false},
		{"infra", Report{Verdict: Infra, Reason: "no power"}, false},
		{"no verdict", Report{Reason: "x"}, true},
		{"unknown verdict", Report{Verdict: "maybe", Reason: "x"}, true},
		{"fail without reason", Report{Verdict: Fail}, true},
		{"negative duration", Report{Verdict: Pass, Duration: -time.Second}, true},
		{"lines in order", Report{Verdict: Pass, Log: []Line{{At: time.Second}, {At: time.Second}, {At: 2 * time.Second}}}, false},
		{"lines out of order", Report{Verdict: Pass, Log: []Line{{At: 2 * time.Second}, {At: time.Second}}}, true},
	} {
		if err := tt.r.Validate(); (err != nil) != tt.bad {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

func TestRefused(t *testing.T) {
	r := &Refusal{Kind: NothingToTest, Title: "No kernel", Detail: "a has no b"}
	wrapped := fmt.Errorf("inspect: %w", r)
	if Refused(wrapped) != r || Refused(errors.New("disk")) != nil || Refused(nil) != nil {
		t.Fatal("Refused")
	}
	if wrapped.Error() != "inspect: a has no b" {
		t.Errorf("%q", wrapped)
	}
}
