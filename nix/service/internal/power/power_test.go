package power

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type call []string

func TestSystemdStartsInstanceUnits(t *testing.T) {
	var calls []call
	s := &Systemd{Unit: "bvf-power@%s.service", Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		return nil, nil
	}}
	if err := s.Off(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.On(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []call{
		{"systemctl", "--no-ask-password", "start", "bvf-power@off.service"},
		{"systemctl", "--no-ask-password", "start", "bvf-power@on.service"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %q", calls)
	}
}

func TestSystemdReportsFailureWithOutput(t *testing.T) {
	s := &Systemd{Unit: "bvf-power@%s.service", Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("Job for bvf-power@on.service failed.\n"), errors.New("exit status 1")
	}}
	err := s.On(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Job for bvf-power@on.service failed") || !strings.Contains(err.Error(), "power on") {
		t.Fatalf("err = %v", err)
	}
}

func TestSystemdDefaultRunnerExecs(t *testing.T) {
	s := &Systemd{Unit: "%s", Systemctl: "echo"}
	if err := s.On(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Systemctl = "false"
	if err := s.Off(context.Background()); err == nil {
		t.Fatal("false succeeded")
	}
}
