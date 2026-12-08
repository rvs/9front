package qemu

import (
	"errors"
	"fmt"
	"strings"

	"bvflab/internal/nvram"
)

// Usage is the launcher's synopsis.
const Usage = "usage: nix qemu [-386 | -amd64 | -arm64 | -riscv64] [-cpuwait] [-nonet] [-smp n] [-vga | -kitty | -kitty-uart] [-emu] [-x [n]]"

// Input is what Launch depends on, so that tests can supply it.
type Input struct {
	Args []string
	Env  func(string) string // "" for unset
	Top  string              // the checkout with binaries in it
	Host Host
}

// flags are the launcher's flags.
type flags struct {
	arch      string
	cpuwait   bool
	net       bool
	smp       string
	vga       bool
	kitty     bool
	kittyuart bool
	emu       bool
	scale     int
}

func parse(args []string, smp string) (*flags, error) {
	o := &flags{arch: "386", net: true, smp: smp}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-386", a == "-amd64", a == "-arm64", a == "-riscv64":
			o.arch = a[1:]
		case a == "-cpuwait":
			o.cpuwait = true
		case a == "-nonet":
			o.net = false
		case a == "-smp":
			if i+1 >= len(args) {
				return nil, errors.New(Usage)
			}
			i++
			o.smp = args[i]
		case a == "-vga":
			o.vga = true
		case a == "-kitty":
			o.kitty, o.kittyuart = true, false
		case a == "-kitty-uart":
			o.kitty, o.kittyuart = true, true
		case a == "-emu":
			o.emu = true
		case len(a) == 3 && strings.HasPrefix(a, "-x") && a[2] >= '0' && a[2] <= '8':
			o.scale = int(a[2] - '0')
		case a == "-x":
			// The scale is optional: the next word is one unless it is a flag.
			o.scale = 1
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				n := args[i]
				if len(n) != 1 || n[0] < '0' || n[0] > '8' {
					return nil, errors.New("-x takes an integer from 0 to 8")
				}
				o.scale = int(n[0] - '0')
			}
		default:
			return nil, errors.New(Usage)
		}
	}
	if o.emu && !o.kitty {
		return nil, errors.New("-emu needs -kitty or -kitty-uart")
	}
	if o.scale != 0 && !o.kitty {
		return nil, errors.New("-x needs -kitty or -kitty-uart")
	}
	return o, nil
}

// env returns the variable k, or def when it is unset or empty.
func env(in Input, k, def string) string {
	if v := in.Env(k); v != "" {
		return v
	}
	return def
}

// Launch is the CI launcher, .github/ci/qemu: the checkout at in.Top
// with binaries in it, booted as the root of a guest with the CI's
// nvram.  ROOT, KERNEL, MEM, SMP, SERIAL and SERVICE in the environment
// override the defaults.
func Launch(in Input) (Machine, error) {
	root := env(in, "ROOT", in.Top)
	service := env(in, "SERVICE", "terminal")
	o, err := parse(in.Args, env(in, "SMP", "1"))
	if err != nil {
		return Machine{}, err
	}

	base := map[string]string{"386": "9pc", "amd64": "9pc64", "arm64": "9qemu", "riscv64": "9rva23"}[o.arch]
	m := Machine{
		Arch:     o.arch,
		Mem:      env(in, "MEM", "512M"),
		SMP:      o.smp,
		BootArgs: []string{"console=0", "user=glenda", "service=" + service, "nobootprompt=virtio9p"},
		Root:     root,
		Serial:   env(in, "SERIAL", "stdio"),
	}
	if o.net {
		m.Net = &Net{MAC: "52:54:00:12:34:56"}
	}
	if o.cpuwait {
		if o.arch != "amd64" && o.arch != "riscv64" {
			return Machine{}, errors.New("cpuwait is available for amd64 and riscv64")
		}
		if !o.net {
			return Machine{}, errors.New("cpuwait needs networking")
		}
		base += "cpuwait"
		m.BootArgs = []string{"console=0", "user=glenda", "service=cpu", "nobootprompt=cpuwait"}
		m.Net.HostFwd = []string{"tcp:127.0.0.1:17019-:17019"}
		m.Root = ""
	}
	m.BootArgs = append(m.BootArgs, "nvram=/dev/sdF0/data")
	// Public test credentials; not for production.
	if m.NVRAM, err = nvram.CI.Sector(); err != nil {
		return Machine{}, err
	}

	if o.kitty {
		if o.kittyuart && !x86(o.arch) {
			return Machine{}, errors.New("-kitty-uart needs an x86 COM2; use -kitty on ARM64 or RISC-V")
		}
		if o.vga || o.cpuwait {
			return Machine{}, errors.New("-kitty needs a terminal kernel without -vga")
		}
		m.Serial = env(in, "SERIAL", "file:"+root+"/.qemu.console.log")
		m.Display = Kitty
		if o.kittyuart {
			m.Display = KittyUART
		}
		m.KittyScale = o.scale
		m.KittyEmu = o.emu || in.Host.OS == "darwin"
	}
	if o.vga {
		if !x86(o.arch) {
			return Machine{}, errors.New("-vga is for x86 kernels")
		}
		m.Display = VGA
	}
	m.Kernel = env(in, "KERNEL", root+"/"+o.arch+"/"+base)
	if _, err := membytes(m.Mem); err != nil && o.arch == "arm64" {
		return Machine{}, fmt.Errorf("MEM must be a size such as 512M, not %s", m.Mem)
	}
	return m, nil
}
