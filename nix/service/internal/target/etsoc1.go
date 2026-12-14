package target

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"bvflab/internal/boot"
	"bvflab/internal/config"
	"bvflab/internal/etsoc1"
)

var etStyle = Style{
	Name:   "etsoc1",
	Doc:    "an Esperanto ET-SoC-1 card: the firmware and kernel are loaded by et-maxion over ssh, and the Maxion's UART judged",
	Shared: true,
	Parse: func(cfg *config.Config, name string, params map[string]json.RawMessage) (*Target, error) {
		var p struct {
			Host      string          `json:"host"`
			SSH       string          `json:"ssh"`
			Console   string          `json:"console"`
			SP        string          `json:"sp"`
			Baud      int             `json:"baud"`
			TypeDelay config.Duration `json:"type_delay"`
			Busy      []string        `json:"busy"`
			Guard     string          `json:"guard"`
			Keep      bool            `json:"keep"`
			Firmware  string          `json:"firmware"`
			DTB       string          `json:"dtb"`
			All       bool            `json:"all"`
			Harts     int             `json:"harts"`
			BootArgs  string          `json:"boot_args"`
			Out       string          `json:"out"`
			Pass      []string        `json:"pass"`
			Fail      []string        `json:"fail"`
			Timeout   config.Duration `json:"timeout"`
			Linger    config.Duration `json:"linger"`
		}
		what := "config: targets." + name
		if err := config.Decode(what, params, &p); err != nil {
			return nil, err
		}
		for k, v := range map[string]string{"host": p.Host, "console": p.Console, "firmware": p.Firmware} {
			if v == "" {
				return nil, fmt.Errorf("%s: %s is required", what, k)
			}
		}
		fw, err := os.ReadFile(p.Firmware)
		if err != nil {
			return nil, fmt.Errorf("%s: firmware: %w", what, err)
		}
		var dtb []byte
		if p.DTB != "" {
			if dtb, err = os.ReadFile(p.DTB); err != nil {
				return nil, fmt.Errorf("%s: dtb: %w", what, err)
			}
		}
		if p.TypeDelay == 0 {
			p.TypeDelay = config.Duration(30 * time.Millisecond)
		}
		if p.Out == "" {
			p.Out = filepath.Join(cfg.StateDir, name)
		}
		t := &etsoc1.Target{
			Card: etsoc1.Card{Host: p.Host, SSH: p.SSH, Console: p.Console, SP: p.SP, Baud: p.Baud,
				TypeDelay: p.TypeDelay.D(), Busy: p.Busy, Guard: p.Guard, Timeout: p.Timeout.D(), Keep: p.Keep},
			Firmware: fw, DTB: dtb, Out: p.Out, Linger: p.Linger.D(),
			Layout: etsoc1.Layout{All: p.All, Harts: p.Harts, BootArgs: p.BootArgs},
		}
		if t.Pass, err = patterns(name, "pass", p.Pass); err != nil {
			return nil, err
		}
		if t.Fail, err = patterns(name, "fail", p.Fail); err != nil {
			return nil, err
		}
		if _, err := t.Layout.DTS(); err != nil && dtb == nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		return &Target{BootArgs: dtb == nil, open: func() (boot.Runner, func(), error) { return boot.Runs(t), nil, nil }}, nil
	},
}
