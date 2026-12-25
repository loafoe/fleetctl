package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newClusterAccessCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access",
		Short: "Manage who may log in to a cluster's Argo CD",
		Long: `Manage who may log in to a cluster's Argo CD through fleetcom.

Enabling it registers the cluster's Argo CD as the application argocd-STACK. From then on,
who gets in is managed like any application's: fleetctl apps grant argocd-STACK. Grants made
with --default argocd reach every such cluster.`,
		Example: `  fleetctl clusters access enable acme
  fleetctl apps grant argocd-acme --role admin --group platform
  fleetctl apps grant argocd-acme --role viewer --user alice@example.com
  fleetctl apps access argocd-acme`,
	}

	var replace, yes, detach bool
	enable := &cobra.Command{
		Use:   "enable STACK",
		Short: "Log the cluster's Argo CD in through fleetcom (runs an up)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeClusterAccess(g, cmd, args[0], yes, detach,
				"Log the Argo CD of "+args[0]+" in through fleetcom? This runs an up of the cluster.",
				func(c *client.Client) (client.ClusterAccessChange, error) {
					return c.EnableClusterAccess(cmd.Context(), args[0], replace)
				},
				"Grant access with: fleetctl apps grant argocd-"+args[0]+" --role admin|viewer --group G | --user U")
		},
	}
	enable.Flags().BoolVar(&replace, "replace", false, "take over from a login the cluster's Argo CD already has")

	disable := &cobra.Command{
		Use:   "disable STACK",
		Short: "Remove that login and its grants again (runs an up; local admin stays)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeClusterAccess(g, cmd, args[0], yes, detach,
				"Remove single sign-on from the Argo CD of "+args[0]+" and delete its grants?",
				func(c *client.Client) (client.ClusterAccessChange, error) {
					return c.DisableClusterAccess(cmd.Context(), args[0])
				}, "")
		},
	}
	for _, c := range []*cobra.Command{enable, disable} {
		c.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
		c.Flags().BoolVar(&detach, "detach", false, "don't follow the up")
	}
	cmd.AddCommand(enable, disable)
	return cmd
}

// changeClusterAccess confirms, makes the change and follows the up it queued.
func changeClusterAccess(g *globals, cmd *cobra.Command, stack string, yes, detach bool, question string,
	change func(*client.Client) (client.ClusterAccessChange, error), hint string) error {
	errOut := cmd.ErrOrStderr()
	if !yes {
		in, ok := cmd.InOrStdin().(*os.File)
		if !ok || !term.IsTerminal(int(in.Fd())) {
			return errors.New("not a terminal: pass --yes to go ahead without confirmation")
		}
		fmt.Fprint(errOut, question+" [y/N] ")
		answer, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && answer == "" {
			return fmt.Errorf("no answer (%v): nothing was changed", err)
		}
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(errOut, "Nothing was changed.")
			return nil
		}
	}
	c, err := g.client()
	if err != nil {
		return err
	}
	res, err := change(c)
	if err != nil {
		return err
	}
	if res.Warning != "" {
		fmt.Fprintln(errOut, "Warning: "+res.Warning)
	}
	if res.Job != nil {
		if detach {
			fmt.Fprintf(errOut, "Queued the up of %s (job %s).\n", stack, res.Job.ID)
		} else {
			fmt.Fprintf(errOut, "Applying to %s (job %s)...\n", stack, res.Job.ID)
			if _, err := followJob(cmd, c, res.Job.ID, cmd.OutOrStdout()); err != nil {
				return err
			}
			fmt.Fprintln(errOut, "Applied. A running cluster picks it up within about five minutes.")
		}
	}
	if hint != "" {
		fmt.Fprintln(errOut, hint)
	}
	return nil
}
