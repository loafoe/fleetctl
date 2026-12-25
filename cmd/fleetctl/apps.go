package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newAppsCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "apps",
		Aliases: []string{"app"},
		Short:   "Manage who can log in to your applications, and with which role",
		Long: `Register an application (Grafana, Argo CD, or anything else with OIDC login and
roles), then give users and groups a role on it. The application is configured once,
with the settings shown at registration; access changes made here apply at the user's
next login.`,
		Example: `  fleetctl apps register obs --type grafana --url https://grafana.example.com
  fleetctl apps grant obs --role editor --group billing --user alice@example.com
  fleetctl apps access obs`,
	}
	cmd.AddCommand(appsListCmd(g), appsGetCmd(g), appsAccessCmd(g), appsTypesCmd(g), appsRegisterCmd(g), appsSetCmd(g),
		appsConfigCmd(g), appsRotateCmd(g), appsDeleteCmd(g), appsGrantCmd(g), appsRevokeCmd(g),
		appsExportCmd(g), appsApplyCmd(g))
	return cmd
}

func appsListCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls", "li", "l"},
		Short:   "List applications",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			res, err := c.ListApps(cmd.Context())
			if err != nil {
				return err
			}
			if len(res.Apps) == 0 && !g.machineOutput() {
				fmt.Fprintln(cmd.ErrOrStderr(), "No applications yet: fleetctl apps register NAME --type TYPE --url URL")
				return nil
			}
			return g.print(cmd, res, "table", func(t *table) {
				t.Header("APP", "TYPE", "USERS", "BINDINGS", "URL")
				for _, a := range res.Apps {
					n := fmt.Sprint(a.Bindings)
					if a.Defaults > 0 {
						n += fmt.Sprintf(" +%d default", a.Defaults)
					}
					t.Row(t.p.Bold(a.ID), a.Type, fmt.Sprint(a.Users), n, a.URL)
				}
			})
		},
	}
}

// appCmd is a subcommand on one named app.
func appCmd(g *globals, use, short string, run func(cmd *cobra.Command, c *client.Client, name string) error) *cobra.Command {
	return &cobra.Command{
		Use:               use + " APP",
		Short:             short,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: g.completeApps,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			return run(cmd, c, args[0])
		},
	}
}

func appsGetCmd(g *globals) *cobra.Command {
	cmd := appCmd(g, "get", "Show an application and its bindings", func(cmd *cobra.Command, c *client.Client, name string) error {
		res, err := c.GetApp(cmd.Context(), name)
		if err != nil {
			return err
		}
		if !g.machineOutput() {
			w := cmd.ErrOrStderr()
			p := painter(w)
			fmt.Fprintf(w, "%s  %s  %s\nRoles: %s    Users with access: %d\n", p.Bold(res.App.ID), res.App.Type, res.App.URL,
				strings.Join(res.App.Roles, " < "), len(res.Access))
			if len(res.Bindings) == 0 {
				fmt.Fprintf(w, "Nobody has access yet: fleetctl apps grant %s --role %s --group NAME\n", name, res.App.Roles[0])
				return nil
			}
		}
		return g.print(cmd, res, "table", func(t *table) {
			t.Header("SUBJECT", "KIND", "ROLE", "FROM")
			for _, b := range res.Bindings {
				from := "this app"
				if b.Default {
					from = "default for all " + res.App.Type
				}
				t.Row(t.p.Bold(b.Display), b.Kind, b.Role, from)
			}
		})
	})
	cmd.Aliases = []string{"show"}
	return cmd
}

func appsAccessCmd(g *globals) *cobra.Command {
	cmd := appCmd(g, "access", "Show who can log in, with which role, and why", func(cmd *cobra.Command, c *client.Client, name string) error {
		res, err := c.GetApp(cmd.Context(), name)
		if err != nil {
			return err
		}
		if len(res.Access) == 0 && !g.machineOutput() {
			fmt.Fprintln(cmd.ErrOrStderr(), "Nobody can log in.")
			return nil
		}
		return g.print(cmd, map[string]any{"access": res.Access}, "table", func(t *table) {
			t.Header("USER", "NAME", "ROLE", "VIA")
			for _, a := range res.Access {
				t.Row(t.p.Bold(a.User.LoginName), orDash(a.User.Name), a.Role, via(a.Via))
			}
		})
	})
	cmd.Aliases = []string{"who"}
	return cmd
}

func appsTypesCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "types",
		Short: "List the kinds of application and their roles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			res, err := c.ListApps(cmd.Context())
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"types": res.Types}, "table", func(t *table) {
				t.Header("TYPE", "NAME", "ROLES (LOWEST FIRST)")
				for _, ty := range res.Types {
					roles := strings.Join(ty.Roles, ", ")
					if roles == "" {
						roles = "your own (--role)"
					}
					t.Row(t.p.Bold(ty.Name), ty.Title, roles)
				}
			})
		},
	}
}

// printSettings shows the settings to paste into the app: the snippets on stdout, what to do
// with them on stderr.
func (g *globals) printSettings(cmd *cobra.Command, v any, snippets []client.Snippet, format int) error {
	if g.machineOutput() {
		return g.print(cmd, v, "yaml", nil)
	}
	if format < 0 || format >= len(snippets) {
		return fmt.Errorf("this app has %d settings formats", len(snippets))
	}
	s := snippets[format]
	fmt.Fprintf(cmd.ErrOrStderr(), "%s:\n\n", s.Title)
	if _, err := io.WriteString(cmd.OutOrStdout(), s.Text); err != nil {
		return err
	}
	if len(snippets) > 1 {
		fmt.Fprintf(cmd.ErrOrStderr(), "\n(other formats: fleetctl apps config APP --format N, 1-%d)\n", len(snippets))
	}
	return nil
}

func appFlags(cmd *cobra.Command, req *client.AppRequest) {
	cmd.Flags().StringVar(&req.URL, "url", "", "where the application is reached, e.g. https://grafana.example.com")
	cmd.Flags().StringSliceVar(&req.Roles, "role", nil, "type oidc: the app's roles, lowest first (e.g. --role reader,writer)")
	cmd.Flags().StringSliceVar(&req.RedirectURIs, "redirect-uri", nil, "type oidc: the app's OAuth callback URL (repeatable)")
	cmd.Flags().StringVar(&req.Claim, "claim", "", "type oidc: the token claim the app reads roles from (default fleetcom_roles)")
}

func appsRegisterCmd(g *globals) *cobra.Command {
	var req client.AppRequest
	cmd := &cobra.Command{
		Use:     "register NAME --type TYPE --url URL",
		Aliases: []string{"create", "add"},
		Short:   "Register an application and get its login settings",
		Example: `  fleetctl apps register obs --type grafana --url https://grafana.example.com
  fleetctl apps register cd --type argocd --url https://argocd.example.com
  fleetctl apps register wiki --type oidc --url https://wiki.example.com \
      --role reader,writer --redirect-uri https://wiki.example.com/oauth/callback`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			// Registering over an existing app would change it: that is what "set" is for
			if _, err := c.GetApp(cmd.Context(), args[0]); err == nil {
				return fmt.Errorf("app %s is registered already: change it with fleetctl apps set", args[0])
			} else if !client.IsStatus(err, 404) {
				return err
			}
			res, err := c.PutApp(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			if !g.machineOutput() {
				w := cmd.ErrOrStderr()
				fmt.Fprintf(w, "Registered %s.", args[0])
				if res.ClientSecret != "" {
					fmt.Fprint(w, painter(w).Yellow(" The settings below hold the client secret, shown only now."))
				}
				fmt.Fprintf(w, "\nNext: put them in the application, then give access:\n  fleetctl apps grant %s --role %s --group NAME\n\n",
					args[0], res.App.Roles[0])
			}
			return g.printSettings(cmd, res, res.Snippets, 0)
		},
	}
	appFlags(cmd, &req)
	cmd.Flags().StringVarP(&req.Type, "type", "t", "", "grafana, argocd or oidc (see: fleetctl apps types)")
	cmd.Flags().BoolVar(&req.Public, "public", false, "type oidc: a client without a secret (PKCE)")
	_ = cmd.MarkFlagRequired("type")
	_ = cmd.MarkFlagRequired("url")
	_ = cmd.RegisterFlagCompletionFunc("type", cobra.FixedCompletions([]string{"grafana", "argocd", "oidc"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func appsSetCmd(g *globals) *cobra.Command {
	var req client.AppRequest
	cmd := appCmd(g, "set", "Change an application's URL (type oidc: also roles, claim, redirect URIs)",
		func(cmd *cobra.Command, c *client.Client, name string) error {
			if req.URL == "" && req.Claim == "" && len(req.Roles) == 0 && len(req.RedirectURIs) == 0 {
				return errors.New("nothing to change: pass --url, --role, --claim or --redirect-uri")
			}
			if _, err := c.GetApp(cmd.Context(), name); err != nil {
				return err
			}
			res, err := c.PutApp(cmd.Context(), name, req)
			if err != nil {
				return err
			}
			if g.machineOutput() {
				return g.print(cmd, res, "yaml", nil)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Changed %s. Settings may have changed: fleetctl apps config %s\n", name, name)
			return nil
		})
	appFlags(cmd, &req)
	return cmd
}

func appsConfigCmd(g *globals) *cobra.Command {
	var format int
	cmd := appCmd(g, "config", "Print the settings to put into the application", func(cmd *cobra.Command, c *client.Client, name string) error {
		res, err := c.GetApp(cmd.Context(), name)
		if err != nil {
			return err
		}
		return g.printSettings(cmd, map[string]any{"issuer": res.Issuer, "clientId": res.App.ClientID, "snippets": res.Snippets},
			res.Snippets, format-1)
	})
	cmd.Flags().IntVar(&format, "format", 1, "which format, for apps with several")
	return cmd
}

func appsRotateCmd(g *globals) *cobra.Command {
	var yes bool
	cmd := appCmd(g, "rotate-secret", "Replace an application's client secret", func(cmd *cobra.Command, c *client.Client, name string) error {
		if !yes {
			if err := confirmWord(cmd, name, "Logins fail until the application has the new secret. Type the app name to confirm: "); err != nil {
				return err
			}
		}
		res, err := c.RotateAppSecret(cmd.Context(), name)
		if err != nil {
			return err
		}
		return g.printSettings(cmd, res, res.Snippets, 0)
	})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

func appsDeleteCmd(g *globals) *cobra.Command {
	var yes bool
	cmd := appCmd(g, "delete", "Remove an application: nobody can log in to it this way any more", func(cmd *cobra.Command, c *client.Client, name string) error {
		if !yes {
			if err := confirmWord(cmd, name, "This removes the app's client and all access to it. Type the app name to confirm: "); err != nil {
				return err
			}
		}
		if err := c.DeleteApp(cmd.Context(), name); err != nil {
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "Deleted %s.\n", name)
		return nil
	})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

func (g *globals) completeApps(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	c, err := g.client()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	res, err := c.ListApps(cmd.Context())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, a := range res.Apps {
		names = append(names, a.ID)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
