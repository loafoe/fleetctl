// Command fleetctl is the command-line client for the fleetcom API:
// log in with your OIDC identity, then manage accounts, clusters and jobs.
//
//	fleetctl login --server https://fleet.example.com
//	fleetctl clusters apply acme -f acme.yaml
//
// The server is --server, else $FLEETCTL_SERVER, else the one last logged in to. Tokens
// come from `fleetctl login` (stored in $FLEETCTL_CONFIG, default
// <user config dir>/fleetctl/config.json, mode 0600) or, for automation, $FLEETCTL_TOKEN:
// a bearer token used as-is. There is deliberately no --token flag: command lines are
// visible to every user on the machine.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/loafoe/fleetctl/pkg/client"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

type globals struct {
	server string
	output string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, painter(os.Stderr).Red("Error:"), err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	g := &globals{}
	root := &cobra.Command{
		Use:           "fleetctl",
		Short:         "Manage clusters through the fleetcom API",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := cmd.Help(); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout())
			return printVersion(cmd)
		},
	}
	root.PersistentFlags().StringVar(&g.server, "server", "", "fleetcom API URL (default $FLEETCTL_SERVER, else the last login)")
	root.PersistentFlags().StringVarP(&g.output, "output", "o", "", "output format: table, yaml or json (default table for lists, yaml otherwise)")
	root.PersistentFlags().BoolVar(&noColor, "no-color", false, "no colours (also off with NO_COLOR, TERM=dumb, or output that is not a terminal)")
	root.AddCommand(newLoginCmd(g), newLogoutCmd(g), newWhoamiCmd(g), newVersionCmd(g),
		newAccountsCmd(g), newClustersCmd(g), newJobsCmd(g), newZonesCmd(g), newWorkersCmd(g),
		newAppsCmd(g), newGroupsCmd(g), newUsersCmd(g))
	return root
}

// resolveServer picks the server: --server, $FLEETCTL_SERVER, then the config's current.
func (g *globals) resolveServer(cfg *config) (string, error) {
	for _, s := range []string{g.server, os.Getenv("FLEETCTL_SERVER"), cfg.Current} {
		if s = normalizeServer(s); s != "" {
			return s, nil
		}
	}
	return "", errors.New("no server: pass --server, set FLEETCTL_SERVER or run fleetctl login --server URL")
}

// client returns an API client whose token comes from $FLEETCTL_TOKEN or the stored login,
// renewed (and the config saved) when it has expired.
func (g *globals) client() (*client.Client, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	server, err := g.resolveServer(cfg)
	if err != nil {
		return nil, err
	}
	if tok := os.Getenv("FLEETCTL_TOKEN"); tok != "" {
		return client.New(server, func(context.Context) (string, error) { return tok, nil }), nil
	}
	return client.New(server, func(ctx context.Context) (string, error) {
		sc := cfg.Servers[server]
		if sc == nil || sc.Credentials == nil {
			return "", fmt.Errorf("not logged in to %s: run fleetctl login --server %s", server, server)
		}
		tok, renewed, err := sc.Credentials.Fresh(ctx)
		if err != nil {
			return "", err
		}
		if renewed {
			if err := cfg.save(); err != nil {
				return "", fmt.Errorf("saving the renewed token: %w", err)
			}
		}
		return tok, nil
	}), nil
}
