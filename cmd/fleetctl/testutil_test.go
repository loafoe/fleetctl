package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// isolate points fleetctl at a fresh config file and clears the environment it reads. Kept in
// its own file, with no imports outside the standard library, so a test that needs only this
// still builds wherever cmd/fleetctl itself builds.
func isolate(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fleetctl", "config.json")
	t.Setenv("FLEETCTL_CONFIG", p)
	t.Setenv("FLEETCTL_SERVER", "")
	t.Setenv("FLEETCTL_TOKEN", "")
	return p
}

// run executes one fleetctl command line.
func run(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(stdin))
	err = cmd.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}
