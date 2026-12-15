package main

import (
	"os"
	"os/exec"
	"runtime"
)

// findBrowser returns how to open a URL in the user's default browser, or nil where there is
// no reliable way. A variable so tests never open one.
var findBrowser = func() func(url string) error {
	return browserOpener(runtime.GOOS, os.Getenv, exec.LookPath)
}

// browserOpener picks the opener for this system, or nil:
//   - not in an SSH session, where a browser would open on the remote machine's own screen, if
//     anywhere;
//   - macOS: open(1);
//   - Linux: xdg-open, but only with a desktop session to show it (DISPLAY or WAYLAND_DISPLAY),
//     not on a headless box or in a container.
func browserOpener(goos string, getenv func(string) string, lookPath func(string) (string, error)) func(url string) error {
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" {
		return nil
	}
	var tool string
	switch goos {
	case "darwin":
		tool = "open"
	case "linux":
		if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
			return nil
		}
		tool = "xdg-open"
	default:
		return nil
	}
	path, err := lookPath(tool)
	if err != nil {
		return nil
	}
	return func(url string) error {
		cmd := exec.Command(path, url)
		// Started, not waited for: the browser carries on by itself; xdg-open's chatter
		// stays out of the terminal (Stdout/Stderr nil discard it)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
}
