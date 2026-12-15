package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/oauth2"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newLoginCmd(g *globals) *cobra.Command {
	var issuer, clientID string
	var scopes []string
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Log in to a fleetcom API server (OIDC device flow)",
		Long: `Log in with the OAuth 2.0 device flow: fleetctl prints a URL and a code, you approve
the login in a browser (on any device), and fleetctl stores the tokens for the server.

On macOS, and on Linux with a desktop session, fleetctl also opens the URL in your default
browser; not in an SSH session. --no-browser (or FLEETCTL_NO_BROWSER=1) turns that off.

The issuer and client ID come from the server's /auth/config; --issuer and --client-id
override them (for servers that predate it). The server becomes the default for later
commands.`,
		Example: "  fleetctl login --server https://fleet.example.com",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			server, err := g.resolveServer(cfg)
			if err != nil {
				return err
			}
			lc := client.LoginConfig{Issuer: issuer, ClientID: clientID}
			if issuer == "" || clientID == "" {
				if lc, err = client.New(server, nil).LoginConfig(ctx); err != nil {
					return err
				}
				if issuer != "" {
					lc.Issuer = issuer
				}
				if clientID != "" {
					lc.ClientID = clientID
				}
			}
			stderr := cmd.ErrOrStderr()
			var open func(string) error
			if !noBrowser && os.Getenv("FLEETCTL_NO_BROWSER") == "" {
				open = findBrowser()
			}
			creds, err := client.DeviceLogin(ctx, lc, scopes, func(da *oauth2.DeviceAuthResponse) {
				url := firstNonEmpty(da.VerificationURIComplete, da.VerificationURI)
				fmt.Fprintf(stderr, "To log in to %s, open\n\n  %s\n\nand confirm the code %s.\n", server, url, da.UserCode)
				if da.VerificationURIComplete == "" {
					fmt.Fprintln(stderr, "(enter the code on that page)")
				}
				if open != nil {
					if err := open(url); err != nil {
						fmt.Fprintf(stderr, "(could not open a browser: %v)\n", err)
					} else {
						fmt.Fprintln(stderr, "(opened in your browser)")
					}
				}
				fmt.Fprintln(stderr, "Waiting for approval...")
			})
			if err != nil {
				return err
			}
			cfg.Servers[server] = &serverConfig{Login: lc, Credentials: &creds}
			cfg.Current = server
			if err := cfg.save(); err != nil {
				return err
			}
			claims, _ := client.Claims(creds.IDToken)
			fmt.Fprintf(stderr, "Logged in to %s as %s.\n", server, identity(claims))

			// The login can succeed and the API still give this identity no access at all
			// (no global role, no account binding): say so now. GET /v1/accounts itself no
			// longer refuses such a caller — it answers 200 with an empty list, per-account
			// RBAC's list routes being visibility-filtered rather than permission-gated — so
			// the check has to read /v1/me's resolved role and accounts instead of a status code.
			c, err := g.client()
			if err != nil {
				return err
			}
			me, err := c.Me(ctx)
			if err != nil {
				if client.IsStatus(err, http.StatusForbidden) {
					return fmt.Errorf("logged in, but the API refuses this identity (groups %v): %w",
						groupsOf(claims, lc.GroupsClaim), err)
				}
				return fmt.Errorf("logged in, but the API check failed: %w", err)
			}
			if me.Role == "" && len(me.Accounts) == 0 {
				return fmt.Errorf("logged in, but this identity has no access anywhere (no global role, no account binding) for groups %v",
					groupsOf(claims, lc.GroupsClaim))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&issuer, "issuer", "", "OIDC issuer URL (default: from the server)")
	cmd.Flags().StringVar(&clientID, "client-id", "", "OIDC client ID (default: from the server)")
	cmd.Flags().StringSliceVar(&scopes, "scopes", nil, "scopes to request (default "+strings.Join(client.DefaultScopes, ",")+")")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "don't open the login page in a browser (also FLEETCTL_NO_BROWSER=1)")
	return cmd
}

func newLogoutCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget the stored tokens for the server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			server, err := g.resolveServer(cfg)
			if err != nil {
				return err
			}
			if sc := cfg.Servers[server]; sc != nil {
				sc.Credentials = nil
			}
			if err := cfg.save(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Logged out of %s.\n", server)
			return nil
		},
	}
}

func newWhoamiCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "whoami",
		Aliases: []string{"wh"},
		Short:   "Show the identity fleetctl calls the API as",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			server, err := g.resolveServer(cfg)
			if err != nil {
				return err
			}
			info := map[string]any{"server": server}
			groupsClaim := "groups"
			var token string
			switch sc := cfg.Servers[server]; {
			case os.Getenv("FLEETCTL_TOKEN") != "":
				token, info["source"] = os.Getenv("FLEETCTL_TOKEN"), "FLEETCTL_TOKEN"
			case sc != nil && sc.Credentials != nil:
				token, info["source"] = sc.Credentials.IDToken, cfg.path
				info["issuer"], info["refreshable"] = sc.Credentials.Issuer, sc.Credentials.RefreshToken != ""
				if sc.Login.GroupsClaim != "" {
					groupsClaim = sc.Login.GroupsClaim
				}
			default:
				return fmt.Errorf("not logged in to %s", server)
			}
			claims, err := client.Claims(token)
			if err != nil {
				return err
			}
			info["identity"], info["subject"] = identity(claims), claims["sub"]
			if fc, ok := claims["federated_claims"].(map[string]any); ok {
				info["connector"] = fc["connector_id"]
			}
			info["groups"] = groupsOf(claims, groupsClaim)
			if exp, ok := claims["exp"].(float64); ok {
				t := time.Unix(int64(exp), 0)
				info["expires"] = t.Format(time.RFC3339)
				if time.Now().After(t) {
					info["expires"] = t.Format(time.RFC3339) + " (expired; renewed on the next call if refreshable)"
				}
			}
			if c, cerr := g.client(); cerr == nil {
				if me, meErr := c.Me(cmd.Context()); meErr == nil {
					info["role"], info["permissions"] = me.Role, me.Permissions
					info["accounts"] = me.Accounts
				} else {
					info["roleError"] = meErr.Error()
				}
			}
			return g.print(cmd, info, "yaml", nil)
		},
	}
}

func identity(claims map[string]any) string {
	if e, _ := claims["email"].(string); e != "" {
		return e
	}
	s, _ := claims["sub"].(string)
	return s
}

func groupsOf(claims map[string]any, claim string) []string {
	if claim == "" {
		claim = "groups"
	}
	var out []string
	switch v := claims[claim].(type) {
	case string:
		out = append(out, v)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
