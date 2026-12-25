package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newUsersCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "users", Aliases: []string{"user", "u"}, Short: "Find users and see what they can access"}

	var limit int
	list := &cobra.Command{
		Use:     "list [SEARCH]",
		Aliases: []string{"ls", "search", "find"},
		Short:   "List users, or search them by part of a name or email",
		Example: "  fleetctl users list\n  fleetctl users list alice",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			res, err := c.SearchUsers(cmd.Context(), strings.Join(args, ""), limit)
			if err != nil {
				return err
			}
			if err := g.print(cmd, res, "table", func(t *table) {
				t.Header("LOGIN", "NAME", "EMAIL", "GROUPS", "ACTIVE")
				for _, u := range res.Users {
					t.Row(t.p.Bold(u.LoginName), orDash(u.Name), orDash(u.Email), orDash(strings.Join(u.Groups, ",")), t.p.State(yesNo(u.Active)))
				}
			}); err != nil {
				return err
			}
			if !g.machineOutput() && res.Total > len(res.Users) {
				fmt.Fprintf(cmd.ErrOrStderr(), "Showing %d of %d: narrow the search, or raise --limit.\n", len(res.Users), res.Total)
			}
			return nil
		},
	}
	list.Flags().IntVar(&limit, "limit", 50, "show at most this many (up to 500)")

	get := &cobra.Command{
		Use:     "get USER",
		Aliases: []string{"g", "access"},
		Short:   "Show a user's groups and every app they can log in to, and why",
		Example: "  fleetctl users get alice@example.com",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			res, err := c.UserAccess(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if !g.machineOutput() && (g.output == "" || g.output == "table") {
				w := cmd.ErrOrStderr()
				p := painter(w)
				fmt.Fprintf(w, "%s  %s\nGroups: %s\n", p.Bold(res.User.LoginName), res.User.Name, orDash(strings.Join(res.Groups, ", ")))
				if len(res.Apps) == 0 {
					fmt.Fprintln(w, "No access to any app.")
					return nil
				}
			}
			return g.print(cmd, res, "table", func(t *table) {
				t.Header("APP", "ROLE", "VIA", "URL")
				for _, a := range res.Apps {
					t.Row(t.p.Bold(a.App), a.Role, via(a.Via), a.URL)
				}
			})
		},
	}
	cmd.AddCommand(list, get)
	return cmd
}

// via says which bindings grant a role, strongest first.
func via(list []client.Via) string {
	parts := make([]string, 0, len(list))
	for _, v := range list {
		s := "direct"
		if v.Kind == client.KindGroup {
			s = "group " + v.Display
		}
		if v.Default {
			s += " (default)"
		}
		if len(list) > 1 {
			s += " " + v.Role
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func newGroupsCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "groups", Aliases: []string{"group", "g"}, Short: "Manage groups of users"}

	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls", "li", "l"},
		Short:   "List groups",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			groups, err := c.ListGroups(cmd.Context())
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"groups": groups}, "table", func(t *table) {
				t.Header("GROUP", "MEMBERS", "ACCESS", "DESCRIPTION")
				for _, gr := range groups {
					t.Row(t.p.Bold(gr.Name), fmt.Sprint(gr.Members), orDash(scopes(gr.Bindings)), orDash(gr.Description))
				}
			})
		},
	}

	get := &cobra.Command{
		Use:               "get GROUP",
		Aliases:           []string{"members"},
		Short:             "Show a group's members and access",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: g.completeGroups,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			res, err := c.GetGroup(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if !g.machineOutput() {
				fmt.Fprintf(cmd.ErrOrStderr(), "Access: %s\n", orDash(scopes(res.Bindings)))
			}
			return g.print(cmd, res, "table", func(t *table) {
				t.Header("LOGIN", "NAME", "EMAIL")
				for _, u := range res.Members {
					t.Row(t.p.Bold(u.LoginName), orDash(u.Name), orDash(u.Email))
				}
			})
		},
	}

	var description string
	create := &cobra.Command{
		Use:     "create GROUP [USER...]",
		Short:   "Create a group, optionally with its first members",
		Example: `  fleetctl groups create billing --description "Billing team" alice@example.com bob@example.com`,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			if err := c.CreateGroup(cmd.Context(), args[0], description); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Created group %s.\n", args[0])
			if len(args) == 1 {
				fmt.Fprintf(cmd.ErrOrStderr(), "Add members with: fleetctl groups add %s USER...\n", args[0])
				return nil
			}
			return addMembers(cmd, c, args[0], args[1:])
		},
	}
	create.Flags().StringVar(&description, "description", "", "what the group is")

	add := &cobra.Command{
		Use:               "add GROUP USER...",
		Short:             "Add users to a group",
		Long:              "Add users, named by login name, email address or ID. If one is unknown, nobody is added.",
		Example:           "  fleetctl groups add billing alice@example.com bob@example.com",
		Args:              cobra.MinimumNArgs(2),
		ValidArgsFunction: g.completeGroups,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			return addMembers(cmd, c, args[0], args[1:])
		},
	}

	remove := &cobra.Command{
		Use:               "remove GROUP USER...",
		Aliases:           []string{"rm"},
		Short:             "Remove users from a group",
		Args:              cobra.MinimumNArgs(2),
		ValidArgsFunction: g.completeGroups,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			for _, u := range args[1:] {
				if err := c.RemoveMember(cmd.Context(), args[0], u); err != nil {
					return err
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Removed %s from %s.\n", u, args[0])
			}
			return nil
		},
	}

	var yes bool
	del := &cobra.Command{
		Use:               "delete GROUP",
		Short:             "Delete a group (revoke its access first)",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: g.completeGroups,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				if err := confirmWord(cmd, args[0], "This deletes the group and its memberships. Type the group name to confirm: "); err != nil {
					return err
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			if err := c.DeleteGroup(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Deleted group %s.\n", args[0])
			return nil
		},
	}
	del.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")

	cmd.AddCommand(list, get, create, add, remove, del)
	return cmd
}

func addMembers(cmd *cobra.Command, c *client.Client, group string, users []string) error {
	added, err := c.AddMembers(cmd.Context(), group, users)
	if err != nil {
		return err
	}
	for _, u := range added {
		fmt.Fprintf(cmd.ErrOrStderr(), "Added %s to %s.\n", u.LoginName, group)
	}
	return nil
}

// scopes lists where a group has access: app:role, the type-wide ones marked.
func scopes(bindings []client.Binding) string {
	parts := make([]string, 0, len(bindings))
	for _, b := range bindings {
		where := b.Scope
		if t, ok := strings.CutPrefix(where, "default:"); ok {
			where = "all " + t
		}
		parts = append(parts, where+":"+b.Role)
	}
	return strings.Join(parts, ", ")
}

func (g *globals) completeGroups(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	c, err := g.client()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	groups, err := c.ListGroups(cmd.Context())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, gr := range groups {
		names = append(names, gr.Name)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
