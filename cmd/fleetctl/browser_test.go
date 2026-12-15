package main

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func init() {
	// No test opens a real browser: those that want to see the call install a recorder
	findBrowser = func() func(string) error { return nil }
}

func TestBrowserOpener(t *testing.T) {
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	var looked []string
	found := func(tool string) (string, error) { looked = append(looked, tool); return "/usr/bin/" + tool, nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }

	for name, c := range map[string]struct {
		goos string
		env  func(string) string
		look func(string) (string, error)
		want string // the tool used, "" for none
	}{
		"macOS":                       {"darwin", env(), found, "open"},
		"macOS over SSH":              {"darwin", env("SSH_CONNECTION", "10.0.0.1 52000 10.0.0.2 22"), found, ""},
		"Linux desktop (X11)":         {"linux", env("DISPLAY", ":0"), found, "xdg-open"},
		"Linux desktop (Wayland)":     {"linux", env("WAYLAND_DISPLAY", "wayland-0"), found, "xdg-open"},
		"Linux, headless":             {"linux", env(), found, ""},
		"Linux without xdg-open":      {"linux", env("DISPLAY", ":0"), missing, ""},
		"Linux over SSH, X forwarded": {"linux", env("DISPLAY", "localhost:10.0", "SSH_TTY", "/dev/pts/1"), found, ""},
		"Windows":                     {"windows", env(), found, ""},
	} {
		looked = nil
		open := browserOpener(c.goos, c.env, c.look)
		if c.want == "" {
			assert.Nil(t, open, name)
			continue
		}
		assert.NotNil(t, open, name)
		assert.Equal(t, []string{c.want}, looked, name)
	}
}
