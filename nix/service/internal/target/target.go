// Package target names the machines that nixy boot boots, and opens them.
//
// A target is a name, a style of boot and the parameters of one machine.
// The style is code: a boot.Machine that knows how its kind of machine
// takes a kernel and runs it, and what it needs to be told, which is the
// keys of the target's stanza in the configuration:
//
//	"targets": {
//		"vm": {"style": "qemu", "arch": "riscv64", "root": "/srv/root-riscv64.tar.gz"},
//		"et": {"style": "etsoc1", "host": "root@esperanto-soc5", "console": "/dev/ttyUSB3", "firmware": "/srv/fw_jump.bin"}
//	}
//
// The board that the file's own keys describe is the target bvf, which
// every configuration has.  To boot another kind of machine, write its
// style (a boot.Machine) and add it to Styles.
package target

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"bvflab/internal/boot"
	"bvflab/internal/config"
)

// A Style is a way of booting: what it is, and how to make a machine
// that boots that way from the keys of its stanza.
type Style struct {
	Name string
	Doc  string
	// Shared says that the machines of the style are hardware that
	// one boot at a time may use, so that they are locked by default.
	Shared bool
	// Parse makes the target from the keys of the stanza, which it
	// reads and checks but does not use: nothing is opened until the
	// target is.  It sets what the style knows, which is everything
	// of the target but its name, style and lock.
	Parse func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error)
}

// Styles are the ways of booting that nixy knows, by name.
func Styles() []Style {
	return []Style{etStyle, qemuStyle, uboot}
}

func style(name string) (Style, bool) {
	for _, s := range Styles() {
		if s.Name == name {
			return s, true
		}
	}
	return Style{}, false
}

// A Target is a machine that can be booted.
type Target struct {
	Name  string
	Style string

	// What a job may carry that the machine does something with; the
	// rest of what is asked of it is refused by the caller.
	Userland bool // a root to boot on
	Script   bool // an rc script to run instead of the tests
	BootArgs bool // the kernel's command line

	// Check says whether a kernel is in the format that the machine
	// boots, before the machine is used; nil if the style has no way
	// to tell.
	Check func(kernel []byte) error

	// Lock is the file that is held while one boot at a time may use
	// the machine; empty if it needs none.
	Lock string

	open func() (boot.Runner, func(), error)
}

// Open takes the machine in hand, ports and all, and returns what boots
// jobs on it and the function that gives it up.  The caller holds the
// lock.
func (t *Target) Open() (boot.Runner, func(), error) {
	r, closeIt, err := t.open()
	if err != nil {
		return nil, nil, err
	}
	if closeIt == nil {
		closeIt = func() {}
	}
	return r, closeIt, nil
}

// An Info says what a target is, without opening it.
type Info struct {
	Name  string
	Style string
	Doc   string
}

// List returns the targets of the configuration, the board first and the
// others by name.
func List(cfg *config.Config) []Info {
	u, _ := style("uboot")
	l := []Info{{Name: config.Board, Style: u.Name, Doc: u.Doc}}
	if cfg.Agent != "" {
		l[0].Doc = "the lab's board, through the agent " + cfg.Agent
	}
	st := cfg.Stanzas()
	names := make([]string, 0, len(st))
	for n := range st {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		s, ok := style(st[n].Style)
		doc := s.Doc
		if !ok {
			doc = "no such style"
		}
		l = append(l, Info{Name: n, Style: st[n].Style, Doc: doc})
	}
	return l
}

// Find returns the target called name, without opening it.
func Find(cfg *config.Config, name string, log *slog.Logger) (*Target, error) {
	if name == config.Board {
		return findBoard(cfg, log), nil
	}
	s, ok := cfg.Stanzas()[name]
	if !ok {
		return nil, fmt.Errorf("target: no target %q, only %s", name, names(cfg))
	}
	st, ok := style(s.Style)
	if !ok {
		var have []string
		for _, k := range Styles() {
			have = append(have, k.Name)
		}
		return nil, fmt.Errorf("config: targets.%s: no style %q, only %s", name, s.Style, strings.Join(have, ", "))
	}
	params := maps(s.Params)
	lock, err := lockOf(cfg, name, params, st.Shared)
	if err != nil {
		return nil, err
	}
	t, err := st.Parse(cfg, name, params)
	if err != nil {
		return nil, err
	}
	t.Name, t.Style, t.Lock = name, st.Name, lock
	return t, nil
}

func names(cfg *config.Config) string {
	var n []string
	for _, i := range List(cfg) {
		n = append(n, i.Name)
	}
	return strings.Join(n, ", ")
}

func maps(m map[string]json.RawMessage) map[string]json.RawMessage {
	c := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

var reLock = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// lockOf takes the "lock" key out of the stanza's keys and returns the
// path of the lock file: the key names a file of the state directory,
// so that stanzas of one machine can share one lock; "lock" is the
// board's own.  Unless it is given, a machine that is shared hardware
// has a lock of its own name and the others have none.
func lockOf(cfg *config.Config, name string, params map[string]json.RawMessage, shared bool) (string, error) {
	file := ""
	if shared {
		file = "lock-" + name
	}
	if b, ok := params["lock"]; ok {
		delete(params, "lock")
		if err := json.Unmarshal(b, &file); err != nil || (file != "" && !reLock.MatchString(file)) {
			return "", fmt.Errorf("config: targets.%s: lock is the name of a file in state_dir, lowercase letters, digits, - and _", name)
		}
	}
	if file == "" {
		return "", nil
	}
	return filepath.Join(cfg.StateDir, file), nil
}

// BoardLock is the lock of the lab's board.
func BoardLock(cfg *config.Config) string {
	return filepath.Join(cfg.StateDir, "lock")
}

// Lock takes the lock file, for as long as the file is open: the lock
// keeps a service and manual boots off a machine at the same time.
func Lock(path, what string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o660)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s is in use (%s held): %w", what, f.Name(), err)
	}
	return f, nil
}

// patterns compiles the regular expressions that a key holds.
func patterns(name, key string, pats []string) ([]*regexp.Regexp, error) {
	var res []*regexp.Regexp
	for _, p := range pats {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("config: targets.%s: %s: %w", name, key, err)
		}
		res = append(res, re)
	}
	return res, nil
}
