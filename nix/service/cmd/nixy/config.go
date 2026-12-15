package main

import (
	"os"
	"path/filepath"

	"nixy/internal/config"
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
