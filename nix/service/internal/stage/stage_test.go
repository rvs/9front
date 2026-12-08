package stage

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSSH writes a script standing in for ssh.  It records its
// arguments and stdin, prints reply and exits with code.
func fakeSSH(t *testing.T, reply string, code int) (*SSH, string) {
	dir := t.TempDir()
	script := filepath.Join(dir, "ssh")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" >" + dir + "/args\ncat >" + dir + "/stdin\nprintf '" + reply + "'\nexit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	return &SSH{Host: "bvflab@10.45.0.60", Key: "/k", KnownHosts: "/kh", Command: script, Timeout: 5 * time.Second, Retries: 1}, dir
}

func TestStageSendsATarOfTheFiles(t *testing.T) {
	s, dir := fakeSSH(t, "staged\n", 0)
	err := s.Stage(map[string][]byte{"kernel": []byte("KERNEL"), "ci.scr": []byte("SCRIPT")})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(dir + "/args")
	a := strings.Split(strings.TrimSpace(string(args)), "\n")
	if a[len(a)-2] != "bvflab@10.45.0.60" || a[len(a)-1] != "stage" || a[len(a)-3] != "--" {
		t.Errorf("args %q", a)
	}
	for _, want := range []string{"IdentitiesOnly=yes", "UserKnownHostsFile=/kh", "StrictHostKeyChecking=yes", "BatchMode=yes", "/k"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("args lack %s", want)
		}
	}
	in, _ := os.ReadFile(dir + "/stdin")
	tr := tar.NewReader(bytes.NewReader(in))
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		names = append(names, h.Name+"="+string(b))
		if h.Mode != 0644 || h.Typeflag != tar.TypeReg {
			t.Errorf("%s: mode %o type %c", h.Name, h.Mode, h.Typeflag)
		}
	}
	// the kernel goes first so that ci.scr never names a missing kernel
	if strings.Join(names, " ") != "kernel=KERNEL ci.scr=SCRIPT" {
		t.Errorf("tar: %q", names)
	}
}

func TestStageRejectsOtherNames(t *testing.T) {
	s, _ := fakeSSH(t, "staged\n", 0)
	if err := s.Stage(map[string][]byte{"../etc/passwd": nil}); err == nil {
		t.Fatal("accepted a bad name")
	}
	if err := s.Stage(map[string][]byte{"kernel": nil}); err == nil {
		t.Fatal("accepted a kernel without ci.scr")
	}
}

func TestFailuresCarryTheBoardsMessage(t *testing.T) {
	s, _ := fakeSSH(t, "bvf-stage: no space\n", 1)
	err := s.Stage(map[string][]byte{"kernel": []byte("K"), "ci.scr": []byte("S")})
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Fatalf("err = %v", err)
	}
	s, _ = fakeSSH(t, "", 0)
	if err := s.Stage(map[string][]byte{"kernel": []byte("K"), "ci.scr": []byte("S")}); err == nil {
		t.Fatal("success without the board saying staged")
	}
}

func TestClearAndCheck(t *testing.T) {
	s, dir := fakeSSH(t, "ok\n", 0)
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(dir + "/args")
	if !strings.HasSuffix(strings.TrimSpace(string(args)), "\nclear") {
		t.Errorf("args %q", args)
	}
	if err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionFailuresAreRetried(t *testing.T) {
	dir := t.TempDir()
	// fails with ssh's connection error code until the third call
	script := filepath.Join(dir, "ssh")
	os.WriteFile(script, []byte("#!/bin/sh\necho x >>"+dir+"/n\n[ $(wc -l <"+dir+"/n) -ge 3 ] || exit 255\necho ok\n"), 0755)
	s := &SSH{Host: "u@h", Command: script, Timeout: 5 * time.Second, Retries: 3, RetryDelay: time.Millisecond}
	if err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Retries = 2
	os.Remove(dir + "/n")
	if err := s.Check(context.Background()); err == nil {
		t.Fatal("succeeded")
	}
}

func TestTimeout(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "ssh")
	os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 10\n"), 0755)
	s := &SSH{Host: "u@h", Command: script, Timeout: 100 * time.Millisecond, Retries: 1}
	start := time.Now()
	if err := s.Clear(); err == nil {
		t.Fatal("succeeded")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout ignored")
	}
}
