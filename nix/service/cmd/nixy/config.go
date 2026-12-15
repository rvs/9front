package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"nixy/internal/config"
	"nixy/internal/target"
)

// hostConfig is the configuration of the host's lab.
const hostConfig = "/etc/nixy/labs.json"

// configPath is the configuration read unless -config names another:
// the user's ~/.config/nixy/labs.json if there is one, else the host's.
func configPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return hostConfig
		}
		dir = filepath.Join(home, ".config")
	}
	p := filepath.Join(dir, "nixy", "labs.json")
	if _, err := os.Stat(p); err != nil {
		return hostConfig
	}
	return p
}

// loadLocal reads the configuration of nixy boot and of the agent: none
// at all is one with only the built-in targets.
func loadLocal(path string) (*config.Config, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b = []byte("{}")
	} else if err != nil {
		return nil, err
	}
	return config.ParseLocal(b)
}

// loadService reads the configuration of the GitHub service.
func loadService(path string) (*config.Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return config.Parse(b)
}

// runConfig prints the path of the configuration, or a key of it or of
// one of its targets: a string as it is, else its JSON; nothing if it
// has no value.  It is how the setup scripts read the lab.
func runConfig(args []string) error {
	fs := flag.NewFlagSet("config", flag.ExitOnError)
	cfgPath := fs.String("config", configPath(), "configuration `file`")
	name := fs.String("target", "", "the key is one of `target`'s")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: nixy config [-config file] [-target name] [key]\n")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() > 1 || (*name != "" && fs.NArg() == 0) {
		fs.Usage()
		os.Exit(2)
	}
	if fs.NArg() == 0 {
		fmt.Println(*cfgPath)
		return nil
	}
	cfg, err := loadLocal(*cfgPath)
	if err != nil {
		return err
	}
	key := fs.Arg(0)
	var v json.RawMessage
	if *name != "" {
		keys, err := target.Keys(cfg, *name)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(keys, func(k config.Key) bool { return k.Name == key })
		if i < 0 {
			return fmt.Errorf("target %s has no key %s", *name, key)
		}
		v = json.RawMessage(keys[i].Value)
	} else {
		b, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		var ok bool
		if v, ok = m[key]; !ok || key == "targets" {
			return fmt.Errorf("the configuration has no key %s", key)
		}
	}
	var s string
	switch {
	case len(v) == 0 || string(v) == "null":
	case json.Unmarshal(v, &s) == nil:
		if s != "" {
			fmt.Println(s)
		}
	default:
		fmt.Println(string(v))
	}
	return nil
}
