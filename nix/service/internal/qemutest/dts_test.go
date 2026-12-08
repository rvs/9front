package qemutest

import "testing"

const tree = `/dts-v1/;

/ {
	#address-cells = <0x02>;
	compatible = "riscv-virtio";

	memory@80000000 {
		device_type = "memory";
		reg = <0x00 0x80000000 0x00 0x80000000>;
	};

	soc {
		serial@10000000 {
			interrupts = <0x0a 0x04>;
		};

		plic@c000000 {
			interrupts-extended = <0x10 0x0b 0x10 0x09>;
		};

		rtc@101000 {
			interrupts = <0x0a 0x04>;
		};
	};
};
`

func TestEdits(t *testing.T) {
	for _, tt := range []struct {
		name string
		e    Edit
		want string
	}{
		{"within", Within("serial@10000000 {", "};", Replace("<0x0a 0x04>", "<0x0a 0x01>")), `/dts-v1/;

/ {
	#address-cells = <0x02>;
	compatible = "riscv-virtio";

	memory@80000000 {
		device_type = "memory";
		reg = <0x00 0x80000000 0x00 0x80000000>;
	};

	soc {
		serial@10000000 {
			interrupts = <0x0a 0x01>;
		};

		plic@c000000 {
			interrupts-extended = <0x10 0x0b 0x10 0x09>;
		};

		rtc@101000 {
			interrupts = <0x0a 0x04>;
		};
	};
};
`},
		{"delete", Delete("plic@c000000 {", "\t\t};"), `/dts-v1/;

/ {
	#address-cells = <0x02>;
	compatible = "riscv-virtio";

	memory@80000000 {
		device_type = "memory";
		reg = <0x00 0x80000000 0x00 0x80000000>;
	};

	soc {
		serial@10000000 {
			interrupts = <0x0a 0x04>;
		};


		rtc@101000 {
			interrupts = <0x0a 0x04>;
		};
	};
};
`},
		{"lines", Edits(Lines("interrupts-extended", ReplaceRe(` 0x[0-9a-f]* 0x09`, "")),
			ReplaceRe(`^/dts`, "/DTS")), `/DTS-v1/;

/ {
	#address-cells = <0x02>;
	compatible = "riscv-virtio";

	memory@80000000 {
		device_type = "memory";
		reg = <0x00 0x80000000 0x00 0x80000000>;
	};

	soc {
		serial@10000000 {
			interrupts = <0x0a 0x04>;
		};

		plic@c000000 {
			interrupts-extended = <0x10 0x0b>;
		};

		rtc@101000 {
			interrupts = <0x0a 0x04>;
		};
	};
};
`},
		{"before after root overlay", Edits(
			Before("\tmemory@80000000 {", "\tmemory@c0000000 {\n\t};\n"),
			After("/dts-v1/;", "/memreserve/ 0x90000000 0x1000000;\n"),
			InRoot("\tdmabus {\n\t};\n"),
			Overlay("/ {\n\tfake {\n\t};\n};\n")), `/dts-v1/;
/memreserve/ 0x90000000 0x1000000;

/ {
	#address-cells = <0x02>;
	compatible = "riscv-virtio";

	memory@c0000000 {
	};
	memory@80000000 {
		device_type = "memory";
		reg = <0x00 0x80000000 0x00 0x80000000>;
	};

	soc {
		serial@10000000 {
			interrupts = <0x0a 0x04>;
		};

		plic@c000000 {
			interrupts-extended = <0x10 0x0b 0x10 0x09>;
		};

		rtc@101000 {
			interrupts = <0x0a 0x04>;
		};
	};
	dmabus {
	};
};
/ {
	fake {
	};
};
`},
	} {
		if got := tt.e(tree); got != tt.want {
			t.Errorf("%s:\n%s\nwant\n%s", tt.name, got, tt.want)
		}
	}
}
