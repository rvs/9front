package config

import "testing"

func TestValue(t *testing.T) {
	for in, want := range map[string]string{"4": "4", "true": "true", "5s": `"5s"`, "/dev/tty": `"/dev/tty"`, `["a"]`: `["a"]`, `"q"`: `"q"`, "": `""`} {
		if got := string(Value(in)); got != want {
			t.Errorf("Value(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestLabKeys(t *testing.T) {
	keys, err := LabKeys("b", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 22 {
		t.Errorf("%d keys documented", len(keys))
	}
	for _, k := range keys {
		if k.Name == "baud" && (k.Type != "integer" || k.Value != "115200") {
			t.Errorf("baud: %+v", k)
		}
		if k.Name == "off_time" && k.Type != "duration" {
			t.Errorf("off_time: %+v", k)
		}
		if k.Name == "serial" && k.Value != "" {
			t.Errorf("serial has a default: %+v", k)
		}
	}
}
