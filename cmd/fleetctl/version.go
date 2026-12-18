package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// fleetctlReleaseRepo is where fleetctl's own binaries are published.
const fleetctlReleaseRepo = "loafoe/fleetctl"

// versionCheckTTL is how long a cached latest-release check is trusted before fleetctl asks
// GitHub again.
const versionCheckTTL = 24 * time.Hour

func newVersionCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show the fleetctl version and check for a newer release",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return printVersion(cmd)
		},
	}
}

// printVersion prints the running version and, best-effort, whether a newer release is on
// GitHub. The check is never fatal: fleetctl must keep working offline or against a dev build.
func printVersion(cmd *cobra.Command) error {
	out, p := cmd.OutOrStdout(), painter(cmd.OutOrStdout())
	if version == "dev" {
		fmt.Fprintf(out, "fleetctl %s\n", version)
		return nil
	}
	latest, err := cachedLatestFleetctlRelease(cmd.Context())
	if err != nil {
		fmt.Fprintf(out, "fleetctl %s\n", version)
		fmt.Fprintln(cmd.ErrOrStderr(), p.Dim(fmt.Sprintf("(could not check for a newer release: %v)", err)))
		return nil
	}
	switch compareVersions(version, latest) {
	case -1:
		fmt.Fprintf(out, "fleetctl %s %s\n", version, p.Yellow(fmt.Sprintf("(a newer release is available: %s)", latest)))
		fmt.Fprintf(out, "  https://github.com/%s/releases/tag/%s\n", fleetctlReleaseRepo, latest)
	case 1:
		fmt.Fprintf(out, "fleetctl %s %s\n", version, p.Dim(fmt.Sprintf("(ahead of the latest release %s)", latest)))
	default:
		fmt.Fprintf(out, "fleetctl %s %s\n", version, p.Green("(up to date)"))
	}
	return nil
}

type githubRelease struct {
	TagName string `json:"tag_name"`
}

// cachedLatestFleetctlRelease is latestFleetctlRelease, but checks GitHub only once per
// versionCheckTTL, caching the result in fleetctl's config file. A load or save failure just
// falls back to an uncached check: the version command must still work without a config file.
func cachedLatestFleetctlRelease(ctx context.Context) (string, error) {
	cfg, cfgErr := loadConfig()
	if cfgErr == nil && cfg.VersionCheck != nil && time.Since(cfg.VersionCheck.CheckedAt) < versionCheckTTL {
		return cfg.VersionCheck.Latest, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	latest, err := latestFleetctlRelease(ctx)
	if err != nil {
		return "", err
	}
	if cfgErr == nil {
		cfg.VersionCheck = &versionCheckCache{CheckedAt: time.Now(), Latest: latest}
		_ = cfg.save()
	}
	return latest, nil
}

// latestFleetctlRelease returns the tag name of the latest GitHub release of fleetctlReleaseRepo,
// e.g. "v0.90.5".
func latestFleetctlRelease(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/repos/"+fleetctlReleaseRepo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "fleetctl")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github: unexpected status %s", resp.Status)
	}
	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", err
	}
	if rel.TagName == "" {
		return "", fmt.Errorf("github: release has no tag_name")
	}
	return rel.TagName, nil
}

// compareVersions compares two "vX.Y.Z" tags, returning -1, 0 or 1. Anything that doesn't
// parse as three dot-separated integers falls back to a plain string compare.
func compareVersions(a, b string) int {
	pa, oka := parseSemver(a)
	pb, okb := parseSemver(b)
	if !oka || !okb {
		return strings.Compare(a, b)
	}
	for i := range pa {
		switch {
		case pa[i] < pb[i]:
			return -1
		case pa[i] > pb[i]:
			return 1
		}
	}
	return 0
}

func parseSemver(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
