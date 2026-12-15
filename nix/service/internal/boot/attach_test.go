package boot

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestAttachNeedsAConsoleToTypeAt(t *testing.T) {
	f := &fake{onStart: func(*pipe) {}}
	err := Attach(context.Background(), f, Job{}, Terminal{In: strings.NewReader(""), Out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "cannot be typed at") {
		t.Errorf("err = %v", err)
	}
	if got := f.got(); got != "prepare close" {
		t.Errorf("calls %q", got)
	}
}

func TestAttachEndsWithTheConsole(t *testing.T) {
	var typed bytes.Buffer
	f := &fake{input: &typed, onStart: func(p *pipe) { p.say("hello\r\n"); p.end(io.EOF) }}
	var out bytes.Buffer
	// what is typed is not read until the console has ended
	in, w := io.Pipe()
	defer w.Close()
	if err := Attach(context.Background(), f, Job{}, Terminal{In: in, Out: &out}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "hello\r\n" {
		t.Errorf("console %q", out.String())
	}
	if got := f.got(); got != "prepare start stop close" {
		t.Errorf("calls %q", got)
	}
}

func TestAttachTypesUpToTheEscape(t *testing.T) {
	var typed bytes.Buffer
	f := &fake{input: &typed, onStart: func(p *pipe) {}}
	in := strings.NewReader("ls\r\x1dexit\r")
	if err := Attach(context.Background(), f, Job{}, Terminal{In: in, Out: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if typed.String() != "ls\r" {
		t.Errorf("typed %q", typed.String())
	}
	if got := f.got(); got != "prepare start stop close" {
		t.Errorf("calls %q", got)
	}
}
