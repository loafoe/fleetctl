package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/loafoe/fleetctl/pkg/client"
)

// newUpCmd is `pulumi up` for a cluster: the stored spec, previewed and confirmed first.
func newUpCmd(g *globals) *cobra.Command {
	var yes, detach bool
	cmd := &cobra.Command{
		Use:   "up STACK",
		Short: "Run pulumi up with the stored spec: preview, confirm, apply",
		Long: `Run an up of the cluster's stored spec, like pulumi up: preview it, show the changes, ask,
then apply exactly what was previewed (if the spec changes in between, nothing is applied
and you are asked to preview again). No changes, no up.

--yes skips the preview and the question (pulumi up --yes --skip-preview). To change the
spec, use apply -f; this applies what is stored.`,
		Example: "  fleetctl clusters up acme\n  fleetctl clusters up acme --yes --detach",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stack := args[0]
			in, isFile := cmd.InOrStdin().(*os.File)
			interactive := isFile && term.IsTerminal(int(in.Fd()))
			if !yes && !interactive {
				return errors.New("not a terminal, so nobody to confirm: pass --yes to run the up without a preview")
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			ctx, out, errOut := cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr()

			var specHash string
			if !yes {
				j, err := c.PreviewCluster(ctx, stack)
				if err != nil {
					return err
				}
				fmt.Fprintf(errOut, "Previewing %s (job %s)...\n", stack, j.ID)
				done, err := followJob(cmd, c, j.ID, out)
				if err != nil {
					return err
				}
				changes, hash, err := client.PreviewOutcome(done)
				if err != nil {
					return err
				}
				if !client.HasChanges(changes) {
					fmt.Fprintln(errOut, "No changes: nothing to do.")
					return nil
				}
				p := painter(errOut)
				fmt.Fprintf(errOut, "\n%s %s\n%s ", p.Bold("Changes:"), p.Yellow(changeLine(changes)), p.Bold("Do you want to perform this update? [y/N]"))
				answer, err := bufio.NewReader(in).ReadString('\n')
				if err != nil && answer == "" {
					return fmt.Errorf("no answer (%v): not applied", err)
				}
				if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
					fmt.Fprintln(errOut, "Not applied.")
					return nil
				}
				specHash = hash
			}

			j, err := c.UpCluster(ctx, stack, specHash)
			if err != nil {
				return err
			}
			return g.queued(cmd, c, j, !detach)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "no preview, no question: queue the up straight away")
	cmd.Flags().BoolVar(&detach, "detach", false, "queue the up and return instead of following it")
	return cmd
}

// changeLine is "2 to update, 1 to replace" from Pulumi's change counts.
func changeLine(changes map[string]int) string {
	var parts []string
	for op, n := range changes {
		if n > 0 && op != "same" && op != "read" {
			parts = append(parts, fmt.Sprintf("%d to %s", n, op))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}
