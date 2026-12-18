package main

import (
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.90.5", "v0.90.5", 0},
		{"v0.1.0", "v0.90.5", -1},
		{"v99.0.0", "v0.90.5", 1},
		{"v0.90.4", "v0.90.5", -1},
		{"v0.90.5", "v0.90.4", 1},
		{"dev", "v0.90.5", -1}, // falls back to string compare: not a claim either way
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestVersionCmdPrintsVersion(t *testing.T) {
	isolate(t)
	stdout, _, err := run(t, "", "version")
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	if stdout != "fleetctl dev\n" {
		t.Errorf("stdout = %q, want %q", stdout, "fleetctl dev\n")
	}
}

func TestBareInvocationPrintsHelpThenVersion(t *testing.T) {
	isolate(t)
	stdout, _, err := run(t, "")
	if err != nil {
		t.Fatalf("bare invocation: %v", err)
	}
	if !strings.Contains(stdout, "Usage:") {
		t.Errorf("stdout = %q, want it to contain the standard help", stdout)
	}
	if !strings.HasSuffix(stdout, "fleetctl dev\n") {
		t.Errorf("stdout = %q, want it to end with the version", stdout)
	}
}
