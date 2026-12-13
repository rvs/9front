package qemu

import (
	"strings"
	"testing"
)

const sample = `/dts-v1/;

/ {
	model = "riscv-virtio,qemu";
	compatible = "riscv-virtio";

	memory@80000000 {
		device_type = "memory";
		reg = <0x00 0x80000000 0x00 0x80000000>;
	};

	soc {
		plic@c000000 {
			interrupts-extended = <0x03 0x0b 0x03 0x09 0x02 0x0b 0x02 0x09>;
		};
		serial@10000000 {
			interrupts = <0x0a 0x04>;
		};
		serial@10001000 {
			interrupts = <0x0b 0x04>;
		};
	};
};
`

func edit(f func(*DTS)) (string, error) {
	d := NewDTS(sample)
	f(d)
	return d.String(), d.Err()
}

func TestDTS(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    func(*DTS)
		in   []string // lines the result has
		out  []string // and has not
	}{
		{"Replace", func(d *DTS) { d.Replace("0x00 0x80000000>;", "0x00 0x40000000>;") },
			[]string{"\t\treg = <0x00 0x80000000 0x00 0x40000000>;"}, []string{"0x80000000>;"}},
		{"Sub", func(d *DTS) { d.Sub(`compatible = "([a-z-]+)"`, `compatible = "k1-x", "$1"`) },
			[]string{`compatible = "k1-x", "riscv-virtio";`}, nil},
		{"SubOn", func(d *DTS) { d.SubOn(`^\t\t\tinterrupts-extended`, ` 0x[0-9a-f]* 0x09`, "") },
			[]string{"\t\t\tinterrupts-extended = <0x03 0x0b 0x02 0x0b>;"}, []string{"0x09"}},
		{"SubIn", func(d *DTS) { d.SubIn(`serial@10000000 \{`, `};`, `<0x0a 0x04>`, `<0x0a 0x01>`) },
			[]string{"interrupts = <0x0a 0x01>;", "interrupts = <0x0b 0x04>;"}, []string{"<0x0a 0x04>"}},
		{"Delete", func(d *DTS) { d.Delete("model = ") }, nil, []string{"model"}},
		{"DeleteRange", func(d *DTS) { d.DeleteRange(`plic@c000000 \{`, `^\t\t\};`) },
			[]string{"\t\tserial@10000000 {"}, []string{"plic", "interrupts-extended"}},
		{"InsertBefore", func(d *DTS) { d.InsertBefore(`^\tmemory@80000000 \{`, "\tmemory@c0000000 {\n\t};") },
			[]string{"\tmemory@c0000000 {", "\tmemory@80000000 {"}, nil},
		{"InsertAfter", func(d *DTS) { d.InsertAfter(`^\t*soc \{`, "\t\tx;") }, []string{"\t\tx;"}, nil},
		{"Add", func(d *DTS) { d.Add("\tnew {\n\t};") }, []string{"\tnew {", "\t};", "};"}, nil},
		{"Append", func(d *DTS) { d.Append("/ { x; };") }, []string{"/ { x; };"}, nil},
		{"MemReserve", func(d *DTS) { d.MemReserve(0x90000000, 0x1000000) }, []string{"/memreserve/ 0x90000000 0x1000000;"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := edit(tc.f)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range tc.in {
				if !strings.Contains(s, l) {
					t.Errorf("no %q in\n%s", l, s)
				}
			}
			for _, l := range tc.out {
				if strings.Contains(s, l) {
					t.Errorf("%q in\n%s", l, s)
				}
			}
		})
	}
}

func TestDTSOrder(t *testing.T) {
	s, err := edit(func(d *DTS) {
		d.MemReserve(0x1000, 0x1000)
		d.MemReserve(0x3000, 0x800)
		d.Add("\tlast {\n\t};")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "/dts-v1/;\n/memreserve/ 0x1000 0x1000;\n/memreserve/ 0x3000 0x800;\n") {
		t.Errorf("header:\n%s", s)
	}
	if !strings.HasSuffix(s, "\tlast {\n\t};\n};\n") {
		t.Errorf("end:\n%s", s)
	}
}

// An edit that matches nothing is an error, not a quiet no-op.
func TestDTSNoMatch(t *testing.T) {
	for name, f := range map[string]func(*DTS){
		"Replace":      func(d *DTS) { d.Replace("nothing", "x") },
		"Sub":          func(d *DTS) { d.Sub("nothing", "x") },
		"SubOn":        func(d *DTS) { d.SubOn("nothing", "model", "x") },
		"SubIn":        func(d *DTS) { d.SubIn("nothing", "};", "model", "x") },
		"Delete":       func(d *DTS) { d.Delete("nothing") },
		"DeleteRange":  func(d *DTS) { d.DeleteRange("nothing", "};") },
		"InsertBefore": func(d *DTS) { d.InsertBefore("nothing", "x") },
		"InsertAfter":  func(d *DTS) { d.InsertAfter("nothing", "x") },
		"bad regexp":   func(d *DTS) { d.Sub("(", "x") },
	} {
		t.Run(name, func(t *testing.T) {
			s, err := edit(f)
			if err == nil {
				t.Error("no error")
			}
			if s != sample {
				t.Errorf("changed the source:\n%s", s)
			}
		})
	}
	d := NewDTS("")
	d.Add("x")
	d.MemReserve(0, 1)
	if d.Err() == nil {
		t.Error("an empty source took Add and MemReserve")
	}
}
