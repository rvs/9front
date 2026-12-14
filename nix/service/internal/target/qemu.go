package target

import (
	"encoding/json"
	"fmt"

	"bvflab/internal/boot"
	"bvflab/internal/config"
	"bvflab/internal/qemu"
)

var qemuStyle = Style{
	Name: "qemu",
	Doc:  "a QEMU machine of an architecture, booting the kernel on a root that it mounts over virtio-9p",
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		var p struct {
			Arch     string          `json:"arch"`
			Binary   string          `json:"binary"`
			Root     string          `json:"root"`
			Nvram    string          `json:"nvram"`
			Service  string          `json:"service"`
			Mem      string          `json:"mem"`
			SMP      int             `json:"smp"`
			NoNet    bool            `json:"no_net"`
			Accel    string          `json:"accel"`
			Dir      string          `json:"dir"`
			BootArgs string          `json:"boot_args"`
			Pass     []string        `json:"pass"`
			Fail     []string        `json:"fail"`
			Timeout  config.Duration `json:"timeout"`
			Linger   config.Duration `json:"linger"`
		}
		what := "config: targets." + name
		if err := config.Decode(what, params, &p); err != nil {
			return nil, err
		}
		if _, err := qemu.Binary(p.Arch); err != nil {
			return nil, fmt.Errorf("%s: arch: %w", what, err)
		}
		t := &qemu.Target{
			Boot: qemu.Boot{Arch: p.Arch, Binary: p.Binary, Nvram: p.Nvram, Service: p.Service, Mem: p.Mem,
				SMP: p.SMP, NoNet: p.NoNet, Accel: p.Accel, Args: p.BootArgs, Name: name},
			Root: p.Root, Dir: p.Dir, Timeout: p.Timeout.D(), Linger: p.Linger.D(),
		}
		var err error
		if t.Pass, err = patterns(name, "pass", p.Pass); err != nil {
			return nil, err
		}
		if t.Fail, err = patterns(name, "fail", p.Fail); err != nil {
			return nil, err
		}
		return &Target{Userland: true, BootArgs: true, open: func() (boot.Runner, func(), error) { return boot.Runs(t), nil, nil }}, nil
	},
}
