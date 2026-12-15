package target

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/qemu"
)

// qemuKeys are the keys of a qemu stanza.
type qemuKeys struct {
	Arch       string          `json:"arch" doc:"386, amd64, arm64 or riscv64; required"`
	Root       string          `json:"root" doc:"what the kernel mounts: a directory, used in place, or a .tar.gz of one, unpacked for each job; a job's -userland replaces it"`
	Kernel     string          `json:"kernel" doc:"the kernel to boot when none is given; the root's ARCH/9pc, 9pc64, 9qemu or 9rva23"`
	Binary     string          `json:"binary" doc:"the qemu-system of the architecture"`
	Nvram      string          `json:"nvram" doc:"file of the nvram drive; nixy's, of the user glenda, password glenda in the authdom front"`
	Service    string          `json:"service" doc:"the kernel's service; terminal"`
	Mem        string          `json:"mem" doc:"RAM; 512M"`
	SMP        int             `json:"smp" doc:"CPUs; 1"`
	NoNet      bool            `json:"no_net" doc:"no network card"`
	Accel      string          `json:"accel" doc:"tcg, kvm, hvf, nvmm or whpx; the host's, if it has one for the architecture"`
	CPUWait    bool            `json:"cpuwait" doc:"boot ARCH/...cpuwait, a cpu server that waits for its root on the host's port 17019, for amd64 and riscv64"`
	Display    string          `json:"display" doc:"vga, an x86 VGA window; kitty or kitty-uart, graphics in a kitty terminal, over virtio or the x86 COM2, with -i; none"`
	KittyEmu   bool            `json:"kitty_emu" doc:"kitty's emulated keyboard; always on macOS"`
	KittyScale int             `json:"kitty_scale" doc:"kitty's scale, 1 to 8; the kernel's"`
	Serial     string          `json:"serial" doc:"QEMU's -serial for the console; stdio, or with kitty file:ROOT/.qemu.console.log"`
	Dir        string          `json:"dir" doc:"where each job's files go; the system's temporary directory"`
	BootArgs   string          `json:"boot_args" doc:"the kernel's whole command line, instead of the one the other keys make"`
	Pass       []string        `json:"pass" doc:"patterns of a console line that passes the kernel; the shell's prompt"`
	Fail       []string        `json:"fail" doc:"patterns of a console line that fails the kernel; a panic"`
	Timeout    config.Duration `json:"timeout" doc:"start to verdict; 3m"`
	Linger     config.Duration `json:"linger" doc:"how long the console is read after the verdict; 1s"`
}

var qemuStyle = Style{
	Name: "qemu",
	Doc:  "a QEMU machine of an architecture, booting the kernel on a root that it mounts over virtio-9p",
	Keys: func(what string, params map[string]json.RawMessage) ([]config.Key, error) {
		var p qemuKeys
		err := config.Decode(what, params, &p)
		return config.Keys(&p, nil), err
	},
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		var p qemuKeys
		what := "config: targets." + name
		if err := config.Decode(what, params, &p); err != nil {
			return nil, err
		}
		if _, err := qemu.Binary(p.Arch); err != nil {
			return nil, fmt.Errorf("%s: arch: %w", what, err)
		}
		t := &qemu.Target{
			Boot: qemu.Boot{Arch: p.Arch, Kernel: p.Kernel, Binary: p.Binary, Nvram: p.Nvram, Service: p.Service,
				Mem: p.Mem, SMP: p.SMP, NoNet: p.NoNet, Accel: p.Accel, Args: p.BootArgs, Name: name,
				CPUWait: p.CPUWait, Display: p.Display, KittyEmu: p.KittyEmu, KittyScale: p.KittyScale, Serial: p.Serial},
			Root: p.Root, Dir: p.Dir, Timeout: p.Timeout.D(), Linger: p.Linger.D(),
		}
		if err := t.Boot.Check(); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		var err error
		if t.Pass, err = patterns(name, "pass", p.Pass); err != nil {
			return nil, err
		}
		if t.Fail, err = patterns(name, "fail", p.Fail); err != nil {
			return nil, err
		}
		tg := &Target{Userland: true, BootArgs: true, Typed: true, Kernel: true}
		switch {
		case p.Display == "kitty" || p.Display == "kitty-uart":
			tg.Attended = "display " + p.Display + " is for a person at a kitty terminal"
		case p.Serial != "" && p.Serial != "stdio":
			tg.Attended = "the console goes to " + p.Serial
		}
		tg.open = func(bool) (boot.Runner, func(), error) { return boot.Runs(t), nil, nil }
		return tg, nil
	},
}

// builtins are the targets that need no configuration: a QEMU of each
// architecture, booting the 9front checkout that holds the directory
// nixy runs in, as the CI builds it.
var builtins = []string{"386", "amd64", "arm64", "riscv64"}

// builtin is the stanza of the built-in target called name.
func builtin(name string) (config.Stanza, bool) {
	for _, a := range builtins {
		if name == "qemu-"+a {
			params := map[string]json.RawMessage{"arch": text(a)}
			if root := checkout(); root != "" {
				params["root"] = text(root)
			}
			return config.Stanza{Style: qemuStyle.Name, Params: params}, true
		}
	}
	if name == etBuiltin {
		return etsoc1Builtin(), true
	}
	return config.Stanza{}, false
}

// checkout is the 9front checkout that holds the working directory, if
// one does.
func checkout() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if fi, err := os.Stat(filepath.Join(dir, "sys/src/9/port")); err == nil && fi.IsDir() {
			return dir
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}
