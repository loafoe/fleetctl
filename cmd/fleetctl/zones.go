package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newZonesCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "zones", Aliases: []string{"zone", "z"}, Short: "Route53 hosted zones in the fleet's accounts"}

	var eligibleOnly bool
	list := &cobra.Command{
		Use:     "list [ACCOUNT]",
		Aliases: []string{"li", "l"},
		Short:   "List an account's hosted zones and which a new cluster could use",
		Long: `List the Route53 hosted zones in an account (every onboarded account without one) and
whether a new cluster could use each as its clusterFqdn: a cluster needs a public zone
named exactly its clusterFqdn, delegated (public DNS answers with the zone's own name
servers, so certificates and records work), and not some cluster's already.

A worker reads the zones through the account's deployer role, so this runs a short job.`,
		Example: "  fleetctl zones list\n  fleetctl zones list 123456789012 --eligible",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			var accounts []string
			if len(args) == 1 {
				accounts = args
			} else {
				all, err := c.ListAccounts(ctx)
				if err != nil {
					return err
				}
				for _, a := range all {
					if a.RoleArn != "" {
						accounts = append(accounts, a.AccountID)
					}
				}
				if len(accounts) == 0 {
					return fmt.Errorf("no onboarded accounts")
				}
			}
			w := cmd.OutOrStdout()
			live := (g.output == "" || g.output == "table") && isTerminal(w) && os.Getenv("TERM") != "dumb"
			var zones []client.ZoneUse
			failed := map[string]string{}
			pending := slices.Clone(accounts)
			var screen *liveScreen
			if live {
				screen = newLiveScreen(w)
				screen.draw(zonesTableText(w, zones, failed, pending))
			}
			for r := range fanOutZones(ctx, c, accounts) {
				pending = slices.DeleteFunc(pending, func(a string) bool { return a == r.account })
				if r.err != nil {
					failed[r.account] = r.err.Error()
				}
				for _, z := range r.zones {
					if !eligibleOnly || z.Eligible {
						zones = append(zones, z)
					}
				}
				sortZones(zones)
				if live {
					screen.draw(zonesTableText(w, zones, failed, pending))
				}
			}
			if !live {
				data := map[string]any{"zones": nonNilZones(zones)}
				if len(failed) > 0 {
					data["errors"] = failed
				}
				if err := g.print(cmd, data, "table", func(t *table) { fillZones(t, zones, failed) }); err != nil {
					return err
				}
			}
			if len(failed) > 0 {
				return fmt.Errorf("%d of %d accounts failed", len(failed), len(accounts))
			}
			return nil
		},
	}
	list.Flags().BoolVar(&eligibleOnly, "eligible", false, "only the zones a new cluster could use")
	cmd.AddCommand(list)
	return cmd
}

// zoneFollowers bounds how many accounts' zones jobs fleetctl queues and follows at once;
// the workers' concurrency bounds how many run.
const zoneFollowers = 16

// zonePollInterval: zones jobs take about a second, so they are polled more often than
// long jobs (followInterval).
var zonePollInterval = time.Second

type zonesResult struct {
	account string
	zones   []client.ZoneUse
	err     error
}

// fanOutZones queues and follows a zones job per account concurrently and sends each
// account's result as soon as its job finishes; the channel closes after the last one.
func fanOutZones(ctx context.Context, c *client.Client, accounts []string) <-chan zonesResult {
	out := make(chan zonesResult, len(accounts))
	sem := make(chan struct{}, zoneFollowers)
	var wg sync.WaitGroup
	for _, acct := range accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out <- zonesOf(ctx, c, acct)
		}()
	}
	go func() {
		wg.Wait()
		close(out)
	}()
	return out
}

func zonesOf(ctx context.Context, c *client.Client, acct string) zonesResult {
	j, err := c.RequestZones(ctx, acct)
	if err != nil {
		return zonesResult{account: acct, err: err}
	}
	done, err := c.FollowJob(ctx, j.ID, io.Discard, zonePollInterval)
	if err != nil {
		return zonesResult{account: acct, err: err}
	}
	if done.Status == client.StatusFailed {
		return zonesResult{account: acct, err: fmt.Errorf("job %s failed: %s", done.ID, done.Error)}
	}
	zs, err := client.ZonesOutcome(done)
	for i := range zs {
		zs[i].Account = acct
	}
	return zonesResult{account: acct, zones: zs, err: err}
}

func sortZones(zones []client.ZoneUse) {
	sort.SliceStable(zones, func(i, k int) bool {
		if zones[i].Account != zones[k].Account {
			return zones[i].Account < zones[k].Account
		}
		return zones[i].Name < zones[k].Name
	})
}

func nonNilZones(z []client.ZoneUse) []client.ZoneUse {
	if z == nil {
		return []client.ZoneUse{}
	}
	return z
}

// fillZones is the zones table, with a row per account that failed.
func fillZones(t *table, zones []client.ZoneUse, failed map[string]string) {
	t.Header("ACCOUNT", "ZONE", "TYPE", "RECORDS", "DELEGATED", "USED BY", "ELIGIBLE", "NOTE")
	for _, z := range zones {
		kind, delegated := "public", t.p.State(yesNo(z.Delegated))
		if z.Private {
			kind, delegated = t.p.Dim("private"), t.p.Dim("-")
		}
		eligible, note := t.p.Green("yes"), ""
		if !z.Eligible {
			eligible, note = t.p.Red("no"), z.Reason
		}
		t.Row(z.Account, t.p.Bold(z.Name), kind, strconv.FormatInt(z.Records, 10), delegated,
			orDash(z.UsedBy), eligible, t.p.Dim(note))
	}
	accts := make([]string, 0, len(failed))
	for a := range failed {
		accts = append(accts, a)
	}
	sort.Strings(accts)
	for _, a := range accts {
		t.Row(a, "-", "-", "-", "-", "-", t.p.Red("error"), t.p.Red(failed[a]))
	}
}

// zonesTableText renders the table so far, with a line naming the accounts still pending.
func zonesTableText(w io.Writer, zones []client.ZoneUse, failed map[string]string, pending []string) string {
	t := &table{p: painter(w)}
	fillZones(t, zones, failed)
	var b bytes.Buffer
	_ = t.render(&b)
	if len(pending) > 0 {
		names := pending
		if len(names) > 5 {
			names = append(slices.Clone(names[:5]), fmt.Sprintf("+%d more", len(pending)-5))
		}
		b.WriteString(t.p.Dim(fmt.Sprintf("waiting for %d account(s): %s", len(pending), strings.Join(names, ", "))) + "\n")
	}
	return b.String()
}

// liveScreen redraws a block of lines in place on a terminal: back up over what it drew
// last (counting wrapped lines) and draw anew.
type liveScreen struct {
	w     io.Writer
	rows  int
	width func() int
}

func newLiveScreen(w io.Writer) *liveScreen {
	return &liveScreen{w: w, width: func() int {
		if f, ok := w.(*os.File); ok {
			if cols, _, err := term.GetSize(int(f.Fd())); err == nil && cols > 0 {
				return cols
			}
		}
		return 80
	}}
}

func (s *liveScreen) draw(text string) {
	if s.rows > 0 {
		fmt.Fprintf(s.w, "\x1b[%dA\r\x1b[J", s.rows) // up to where the block began, clear below
	}
	_, _ = io.WriteString(s.w, text)
	s.rows = screenRows(text, s.width())
}

// screenRows is how many terminal rows text takes at the given width.
func screenRows(text string, width int) int {
	rows := 0
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		rows += max(1, (visibleLen(line)+width-1)/width)
	}
	return rows
}
