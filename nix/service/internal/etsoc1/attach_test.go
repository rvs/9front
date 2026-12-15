package etsoc1

import (
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"nixy/internal/boot"
)

type screen struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *screen) until(t *testing.T, want string) {
	t.Helper()
	for i := 0; i < 500 && !strings.Contains(s.String(), want); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(s.String(), want) {
		t.Fatalf("screen lacks %q: %q", want, s.String())
	}
}

func TestAttachTypesAtTheMaxion(t *testing.T) {
	f := newCard(t, "0", answers)
	tg := newTarget(f)
	keys, typist := io.Pipe()
	var out screen
	done := make(chan error, 1)
	go func() {
		done <- boot.Attach(t.Context(), tg, boot.Job{Nonce: "n", Kernel: images.Kernel}, boot.Terminal{In: keys, Out: &out})
	}()
	out.until(t, "9front")
	typist.Write([]byte("cat /dev/cputype\r"))
	out.until(t, "vendor 0x")
	typist.Write([]byte{boot.Escape})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("^] did not leave the console")
	}
	if line := <-f.typed; line != "cat /dev/cputype" {
		t.Errorf("the Maxion got %q", line)
	}
	if !exists(f, "stopped") {
		t.Error("the Maxion was not stopped")
	}
}
