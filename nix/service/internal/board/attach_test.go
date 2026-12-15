package board

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"nixy/internal/boot"
)

type typed struct {
	mu sync.Mutex
	b  strings.Builder
}

func (t *typed) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.Write(p)
}

func (t *typed) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
}

// screen is a terminal's output, which a test waits on.
type screen struct{ typed }

func (s *screen) until(t *testing.T, want string) {
	t.Helper()
	for i := 0; i < 500 && !strings.Contains(s.String(), want); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(s.String(), want) {
		t.Fatalf("screen lacks %q: %q", want, s.String())
	}
}

func TestAttachTypesAtTheBoardAndBringsItBackToLinux(t *testing.T) {
	f := &fakeLab{scenario: twoBoots(func(n string) []chunk {
		return jobBoot(n, "Plan 9\r\n", "term% ")
	}, linuxBoot)}
	b := newBoard(f, cfg())
	var in typed
	b.Input = &in
	keys, typist := io.Pipe()
	var out screen
	done := make(chan error, 1)
	go func() {
		done <- boot.Attach(context.Background(), b, Job{Nonce: "abc", Kernel: []byte("k")}, boot.Terminal{In: keys, Out: &out})
	}()
	out.until(t, "term% ")
	typist.Write([]byte("ls\r"))
	for i := 0; i < 500 && in.String() != "ls\r"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	typist.Write([]byte{boot.Escape})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if in.String() != "ls\r" {
		t.Errorf("typed %q", in.String())
	}
	// staged, cycled on, and after ^] cycled back into Linux
	if got := f.callString(); got != "clear stage off discard on off discard on" {
		t.Errorf("calls: %s", got)
	}
	if strings.Contains(out.String(), "BeagleV login") {
		t.Errorf("Linux's boot reached the terminal: %q", out.String())
	}
}
