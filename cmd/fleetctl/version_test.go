package main

import (
	"context"
	"strings"
	"testing"
	"time"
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

func TestCachedLatestFleetctlReleaseUsesFreshCache(t *testing.T) {
	isolate(t)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.VersionCheck = &versionCheckCache{CheckedAt: time.Now(), Latest: "v1.2.3"}
	if err := cfg.save(); err != nil {
		t.Fatal(err)
	}
	// A fresh cache entry must short-circuit before ever reaching the network, so this must
	// return the cached value regardless of connectivity.
	latest, err := cachedLatestFleetctlRelease(context.Background())
	if err != nil {
		t.Fatalf("cachedLatestFleetctlRelease: %v", err)
	}
	if latest != "v1.2.3" {
		t.Errorf("latest = %q, want the cached %q", latest, "v1.2.3")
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
