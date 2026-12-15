package config

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSet(t *testing.T) {
	c, err := ParseLocal([]byte(`{"serial": "/dev/ttyUSB0", "linger": "5s", "targets": {"vm": {"style": "qemu", "arch": "amd64"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Set(map[string]json.RawMessage{"baud": Value("9600"), "boot_args": Value("console=0 x=y")})
	if err != nil {
		t.Fatal(err)
	}
	if s.Baud != 9600 || s.BootArgs != "console=0 x=y" || s.Serial != "/dev/ttyUSB0" || s.Linger.D() != 5*time.Second {
		t.Errorf("set: %+v", s)
	}
	if c.Baud == 9600 {
		t.Errorf("c changed")
	}
	if _, ok := s.Stanzas()["vm"]; !ok {
		t.Errorf("targets lost")
	}
	if s.Board().Pass == nil || s.Board().LinuxReady == nil {
		t.Errorf("patterns not compiled")
	}
	for _, k := range []string{"agent", "nope"} {
		if _, err := c.Set(map[string]json.RawMessage{k: Value("x")}); err == nil {
			t.Errorf("set %s: no error", k)
		}
	}
	if _, err := c.Set(map[string]json.RawMessage{"baud": Value("fast")}); err == nil {
		t.Errorf("baud fast: no error")
	}
}

func TestValue(t *testing.T) {
	for in, want := range map[string]string{"4": "4", "true": "true", "5s": `"5s"`, "/dev/tty": `"/dev/tty"`, `["a"]`: `["a"]`, `"q"`: `"q"`, "": `""`} {
		if got := string(Value(in)); got != want {
			t.Errorf("Value(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestLabKeys(t *testing.T) {
	c, _ := ParseLocal([]byte(`{}`))
	keys := c.LabKeys()
	if len(keys) != len(labKeys) {
		t.Errorf("%d keys documented, %d lab keys", len(keys), len(labKeys))
	}
	for _, k := range keys {
		if k.Name == "baud" && (k.Type != "integer" || k.Value != "115200") {
			t.Errorf("baud: %+v", k)
		}
		if k.Name == "off_time" && k.Type != "duration" {
			t.Errorf("off_time: %+v", k)
		}
	}
}
