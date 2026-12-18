package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/loafoe/fleetctl/pkg/client"
)

// config is fleetctl's state: the servers logged in to and their tokens. It holds
// refresh tokens, so it is written 0600 in a 0700 directory.
type config struct {
	Current      string                   `json:"current,omitempty"`
	Servers      map[string]*serverConfig `json:"servers,omitempty"`
	VersionCheck *versionCheckCache       `json:"versionCheck,omitempty"`
	path         string
}

// versionCheckCache is the last GitHub release fleetctl saw, so repeated invocations don't
// each spend one of GitHub's 60 unauthenticated requests/hour (shared by everyone behind the
// same office network or CGNAT) just to print the version.
type versionCheckCache struct {
	CheckedAt time.Time `json:"checkedAt"`
	Latest    string    `json:"latest"`
}

type serverConfig struct {
	Login       client.LoginConfig  `json:"login"`
	Credentials *client.Credentials `json:"credentials,omitempty"`
}

// configPath is $FLEETCTL_CONFIG, else fleetctl/config.json in the user config directory.
func configPath() (string, error) {
	if p := os.Getenv("FLEETCTL_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "fleetctl", "config.json"), nil
}

func loadConfig() (*config, error) {
	p, err := configPath()
	if err != nil {
		return nil, err
	}
	cfg := &config{path: p, Servers: map[string]*serverConfig{}}
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if cfg.Servers == nil {
		cfg.Servers = map[string]*serverConfig{}
	}
	return cfg, nil
}

// save replaces the file atomically, so a crash or a concurrent fleetctl never leaves a
// half-written one (and with it a lost, already-rotated refresh token).
func (c *config) save() error {
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.path)
}

// normalizeServer makes "fleet.example.com" and "https://fleet.example.com/" the same key.
func normalizeServer(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if s != "" && !strings.Contains(s, "://") {
		s = "https://" + s
	}
	return s
}
