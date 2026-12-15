package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/loafoe/fleetctl/pkg/client"
)

// revisionPattern is what a masterRevision may look like.
var revisionPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// nextRevision picks the new revision: explicit if given, else the current one + 1 (unset
// counts as 0); it must be valid and differ from the current one.
func nextRevision(current, explicit string) (string, error) {
	next := explicit
	if next == "" {
		switch n, err := strconv.Atoi(current); {
		case current == "":
			next = "1"
		case err != nil || n < 0:
			return "", fmt.Errorf("current masterRevision %q is not a number: pass the next one with --revision", current)
		default:
			next = strconv.Itoa(n + 1)
		}
	}
	if !revisionPattern.MatchString(next) {
		return "", fmt.Errorf("invalid revision %q: use letters, digits and . _ : -", next)
	}
	if next == current {
		return "", fmt.Errorf("masterRevision is already %q", current)
	}
	return next, nil
}

func newBumpCmd(g *globals) *cobra.Command {
	var revision string
	var yes, detach bool
	cmd := &cobra.Command{
		Use:     "bump STACK [--revision R]",
		Aliases: []string{"bu"}, // not "b": ambiguous with bootstrap
		Short:   "Bump masterRevision: replace the master from the current template, config and AMI",
		Long: `Bump the cluster's masterRevision and run up: the master (control plane
and NAT) is replaced from the current template, config and AMI, rolling out what a preview
reports as masterPendingChanges. A numeric revision goes up by one (unset becomes 1);
--revision sets any other value.

Like clusters up it previews first: the spec with the new revision, so the replacement shows
up in the preview, then asks, then applies exactly that spec and follows the up until the new
master reports ready. --yes skips the preview and the question; --detach only queues the up.`,
		Example: "  fleetctl clusters bump acme\n  fleetctl clusters bump acme --revision 2026-11-05",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stack := args[0]
			in, isFile := cmd.InOrStdin().(*os.File)
			if !yes && !(isFile && term.IsTerminal(int(in.Fd()))) {
				return errors.New("not a terminal, so nobody to confirm: pass --yes to replace the master without a preview")
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			ctx, out, errOut := cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr()

			d, err := c.GetCluster(ctx, stack)
			if err != nil {
				return err
			}
			spec, err := editableSpec(d.Cluster.Spec)
			if err != nil {
				return err
			}
			if _, own := spec["deployerRoleArn"]; own {
				// GET hides the external ID, so applying the spec as read would drop it
				return errors.New("this spec sets its own deployer role, whose external ID GET does not show: bump it with get --spec, an edit and apply -f")
			}
			current, _ := spec["masterRevision"].(string)
			next, err := nextRevision(current, revision)
			if err != nil {
				return err
			}
			spec["masterRevision"] = next
			proposed, err := json.Marshal(spec)
			if err != nil {
				return err
			}
			fmt.Fprintf(errOut, "masterRevision %s -> %q: the master of %s is replaced.\n", orQuoted(current), next, stack)

			if !yes {
				j, err := c.PreviewClusterSpec(ctx, stack, proposed)
				if err != nil {
					return specError(err)
				}
				fmt.Fprintf(errOut, "Previewing it (job %s)...\n", j.ID)
				done, err := followJob(cmd, c, j.ID, out)
				if err != nil {
					return err
				}
				changes, _, err := client.PreviewOutcome(done)
				if err != nil {
					return err
				}
				p := painter(errOut)
				fmt.Fprintf(errOut, "\n%s %s\n%s ", p.Bold("Changes:"), p.Yellow(orNone(changeLine(changes))), p.Bold("Replace the master of "+stack+"? [y/N]"))
				answer, err := bufio.NewReader(in).ReadString('\n')
				if err != nil && answer == "" {
					return fmt.Errorf("no answer (%v): not applied", err)
				}
				if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
					fmt.Fprintln(errOut, "Not applied.")
					return nil
				}
			}
			_, j, err := c.PutCluster(ctx, stack, proposed)
			if err != nil {
				return specError(err)
			}
			return g.queued(cmd, c, j, !detach)
		},
	}
	cmd.Flags().StringVar(&revision, "revision", "", "the new masterRevision (default: the current one + 1)")
	cmd.Flags().BoolVar(&yes, "yes", false, "no preview, no question: apply straight away")
	cmd.Flags().BoolVar(&detach, "detach", false, "queue the up and return instead of following it")
	return cmd
}

func orQuoted(s string) string {
	if s == "" {
		return "(unset)"
	}
	return strconv.Quote(s)
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
