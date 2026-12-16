package target

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"nixy/internal/boot"
	"nixy/internal/config"
	"nixy/internal/etsoc1"
	"nixy/internal/serial"
)

// etKeys are the keys of an etsoc1 stanza.
type etKeys struct {
	Host      string          `json:"host" doc:"ssh destination of the card's host; required"`
	SSH       string          `json:"ssh" doc:"the ssh program; ssh"`
	Console   string          `json:"console" doc:"the Maxion's UART: a path here, HOST:PATH on HOST over ssh, or :PATH on host; required"`
	SP        string          `json:"sp" doc:"the service processor's UART, as console is, logged if given"`
	Baud      int             `json:"baud" doc:"the UARTs' rate; 115200"`
	TypeDelay config.Duration `json:"type_delay" doc:"pause after each byte typed at the polled console; 30ms"`
	Busy      []string        `json:"busy" doc:"pgrep -f patterns of the host's processes that mean the card is in use; the SDK's"`
	Guard     string          `json:"guard" doc:"sh command, run here, that must succeed before the card is used"`
	Keep      bool            `json:"keep" doc:"leave the kernel running after the boot instead of stopping the Maxion's cores"`
	Firmware  string          `json:"firmware" doc:"OpenSBI's fw_jump.bin, for a kernel that is not an ELF image"`
	DTB       string          `json:"dtb" doc:"the device tree to boot with, instead of the one the layout makes"`
	All       bool            `json:"all" doc:"give 9front all of the card's DRAM, not the GiB it loads in"`
	Harts     int             `json:"harts" doc:"how many of the four harts 9front starts; et-maxion starts that many for an ELF image, all if 0"`
	BootArgs  string          `json:"boot_args" doc:"the kernel's command line, instead of the layout's"`
	Out       string          `json:"out" doc:"directory for the logs and the device tree of the last boot; state_dir/NAME"`
	Pass      []string        `json:"pass" doc:"patterns of a console line that passes the kernel; bootrc's prompt"`
	Fail      []string        `json:"fail" doc:"patterns of a console line that fails the kernel; a panic"`
	Timeout   config.Duration `json:"timeout" doc:"each wait for the console, and start to verdict; 2m"`
	Linger    config.Duration `json:"linger" doc:"how long the console is read after the verdict; 1s"`
}

var etStyle = Style{
	Name:   "etsoc1",
	Doc:    "an Esperanto ET-SoC-1 card: the firmware and kernel, or an ELF image alone, are loaded by et-maxion over ssh, and the Maxion's UART judged",
	Shared: true,
	Keys: func(what string, params map[string]json.RawMessage) ([]config.Key, error) {
		var p etKeys
		err := config.Decode(what, params, &p)
		return config.Keys(&p, nil), err
	},
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		var p etKeys
		what := "config: targets." + name
		if err := config.Decode(what, params, &p); err != nil {
			return nil, err
		}
		for k, v := range map[string]string{"host": p.Host, "console": p.Console} {
			if v == "" {
				return nil, fmt.Errorf("%s: %s is required", what, k)
			}
		}
		if p.TypeDelay == 0 {
			p.TypeDelay = config.Duration(30 * time.Millisecond)
		}
		if p.Out == "" {
			p.Out = filepath.Join(cfg.StateDir, name)
		}
		t := &etsoc1.Target{
			Card: etsoc1.Card{Host: p.Host, SSH: p.SSH, Console: serial.OnHost(p.Console, p.Host),
				SP: serial.OnHost(p.SP, p.Host), Baud: p.Baud,
				TypeDelay: p.TypeDelay.D(), Busy: p.Busy, Guard: p.Guard, Timeout: p.Timeout.D(), Keep: p.Keep},
			Out: p.Out, Linger: p.Linger.D(),
			Layout: etsoc1.Layout{All: p.All, Harts: p.Harts, BootArgs: p.BootArgs},
		}
		var err error
		if t.Pass, err = patterns(name, "pass", p.Pass); err != nil {
			return nil, err
		}
		if t.Fail, err = patterns(name, "fail", p.Fail); err != nil {
			return nil, err
		}
		if _, err := t.Layout.DTS(); err != nil && p.DTB == "" {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		return &Target{
			BootArgs: p.DTB == "", Typed: true,
			Checks: func(profile string) ([]boot.Check, error) {
				if profile == "" {
					profile = etsoc1.ProfileBasic
				}
				return etsoc1.ChecksFor(t.Layout, profile)
			},
			Profiles: []string{etsoc1.ProfileBasic, etsoc1.ProfileET},
			Bench:    etsoc1.Bench,
			Check: func(kernel []byte, use Use) error {
				bare, err := t.Alone(kernel)
				switch {
				case err != nil || bare == nil:
					return err
				case use == Checked:
					return errors.New("etsoc1: an ELF image runs by itself: -check and -bench are for 9front")
				case use == Judged && t.Pass == nil:
					return fmt.Errorf("etsoc1: nothing tells when an ELF image has booted: give %s a pass marker, as in -set 'pass=[\"ok\"]', or take its console with -i", name)
				}
				return nil
			},
			open: func(bool) (boot.Runner, func(), error) {
				var err error
				if t.Firmware, t.DTB, err = images(what, p.Firmware, p.DTB); err != nil {
					return nil, nil, err
				}
				return boot.Runs(t), nil, nil
			},
		}, nil
	},
}

// images reads the card's firmware and device tree, if they are given,
// when the target is opened: it is found, and its checks listed,
// without them.
func images(what, firmware, dtb string) (fw, tree []byte, err error) {
	if firmware != "" {
		if fw, err = os.ReadFile(firmware); err != nil {
			return nil, nil, fmt.Errorf("%s: firmware: %w", what, err)
		}
	}
	if dtb != "" {
		if tree, err = os.ReadFile(dtb); err != nil {
			return nil, nil, fmt.Errorf("%s: dtb: %w", what, err)
		}
	}
	return fw, tree, nil
}
