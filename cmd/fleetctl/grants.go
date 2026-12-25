package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loafoe/fleetctl/pkg/client"
)

// bindingFlags name whom a grant or revoke is about, and where.
type bindingFlags struct {
	groups, users []string
	defaultType   string
}

func (f *bindingFlags) add(cmd *cobra.Command, g *globals) {
	cmd.Flags().StringSliceVarP(&f.groups, "group", "g", nil, "a group (repeatable)")
	cmd.Flags().StringSliceVarP(&f.users, "user", "u", nil, "a user: login name, email or ID (repeatable)")
	cmd.Flags().StringVar(&f.defaultType, "default", "", "every application of this type, instead of one APP")
}

// target is the APP argument or --default, exactly one of them.
func (f *bindingFlags) target(args []string) (client.Target, error) {
	switch {
	case len(args) == 1 && f.defaultType == "":
		return client.Target{App: args[0]}, nil
	case len(args) == 0 && f.defaultType != "":
		return client.Target{Type: f.defaultType}, nil
	default:
		return client.Target{}, errors.New("name one APP, or --default TYPE")
	}
}

func (f *bindingFlags) subjects() ([][2]string, error) {
	var out [][2]string
	for _, g := range f.groups {
		out = append(out, [2]string{client.KindGroup, g})
	}
	for _, u := range f.users {
		out = append(out, [2]string{client.KindUser, u})
	}
	if len(out) == 0 {
		return nil, errors.New("say who: --group NAME and/or --user NAME")
	}
	return out, nil
}

func targetName(t client.Target) string {
	if t.App != "" {
		return t.App
	}
	return "every " + t.Type + " app"
}

func appsGrantCmd(g *globals) *cobra.Command {
	var f bindingFlags
	var role string
	cmd := &cobra.Command{
		Use:     "grant (APP | --default TYPE) --role ROLE (--group G | --user U)...",
		Short:   "Give groups or users a role (replaces the role they had there)",
		Example: "  fleetctl apps grant obs --role editor --group billing --user alice@example.com\n  fleetctl apps grant --default grafana --role admin --group platform",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := f.target(args)
			if err != nil {
				return err
			}
			subjects, err := f.subjects()
			if err != nil {
				return err
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			for _, s := range subjects {
				b, err := c.Grant(cmd.Context(), target, s[0], s[1], role)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "%s %s is now %s on %s.\n", b.Kind, b.Display, b.Role, targetName(target))
			}
			return nil
		},
	}
	f.add(cmd, g)
	cmd.Flags().StringVarP(&role, "role", "r", "", "the role (see: fleetctl apps types)")
	_ = cmd.MarkFlagRequired("role")
	cmd.ValidArgsFunction = g.completeApps
	return cmd
}

func appsRevokeCmd(g *globals) *cobra.Command {
	var f bindingFlags
	cmd := &cobra.Command{
		Use:     "revoke (APP | --default TYPE) (--group G | --user U)...",
		Short:   "Take away the role groups or users were given",
		Example: "  fleetctl apps revoke obs --user alice@example.com",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := f.target(args)
			if err != nil {
				return err
			}
			subjects, err := f.subjects()
			if err != nil {
				return err
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			for _, s := range subjects {
				b, err := c.Revoke(cmd.Context(), target, s[0], s[1])
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Removed %s %s (%s) from %s.\n", b.Kind, b.Display, b.Role, targetName(target))
			}
			if target.App != "" {
				// A revoke does not mean no access: say who still gets in
				for _, u := range f.users {
					if ua, err := c.UserAccess(cmd.Context(), u); err == nil {
						for _, a := range ua.Apps {
							if a.App == target.App {
								fmt.Fprintf(cmd.ErrOrStderr(), "%s still has %s on %s, via %s.\n", ua.User.LoginName, a.Role, a.App, via(a.Via))
							}
						}
					}
				}
			}
			return nil
		},
	}
	f.add(cmd, g)
	cmd.ValidArgsFunction = g.completeApps
	return cmd
}

// bindingFile is what export writes and apply reads.
type bindingFile struct {
	Bindings []bindingLine `yaml:"bindings" json:"bindings"`
}

type bindingLine struct {
	Group string `yaml:"group,omitempty" json:"group,omitempty"`
	User  string `yaml:"user,omitempty" json:"user,omitempty"`
	Role  string `yaml:"role" json:"role"`
}

func appsExportCmd(g *globals) *cobra.Command {
	var f bindingFlags
	cmd := &cobra.Command{
		Use:     "export (APP | --default TYPE)",
		Short:   "Write an application's own bindings as a file for apply",
		Example: "  fleetctl apps export obs > access.yaml",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := f.target(args)
			if err != nil {
				return err
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			var bindings []client.Binding
			if target.App != "" {
				res, err := c.GetApp(cmd.Context(), target.App)
				if err != nil {
					return err
				}
				bindings = res.Bindings
			} else if bindings, err = c.Defaults(cmd.Context(), target.Type); err != nil {
				return err
			}
			file := bindingFile{Bindings: []bindingLine{}}
			for _, b := range bindings {
				if b.Default { // inherited: not this app's to change
					continue
				}
				line := bindingLine{Role: b.Role}
				if b.Kind == client.KindGroup {
					line.Group = b.Display
				} else {
					line.User = b.Display
				}
				file.Bindings = append(file.Bindings, line)
			}
			return writeYAML(cmd.OutOrStdout(), file)
		},
	}
	cmd.Flags().StringVar(&f.defaultType, "default", "", "every application of this type, instead of one APP")
	cmd.ValidArgsFunction = g.completeApps
	return cmd
}

func appsApplyCmd(g *globals) *cobra.Command {
	var f bindingFlags
	var file string
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:     "apply (APP | --default TYPE) -f FILE",
		Short:   "Make an application's bindings match a file, after showing the changes",
		Example: "  fleetctl apps apply obs -f access.yaml",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := f.target(args)
			if err != nil {
				return err
			}
			raw, err := readFile(file, cmd.InOrStdin())
			if err != nil {
				return err
			}
			var in bindingFile
			if err := yaml.Unmarshal(raw, &in); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			if in.Bindings == nil {
				return fmt.Errorf("%s has no bindings: list (write \"bindings: []\" to remove them all)", file)
			}
			wanted := []client.Wanted{}
			for i, l := range in.Bindings {
				switch {
				case l.Group != "" && l.User == "":
					wanted = append(wanted, client.Wanted{Kind: client.KindGroup, Subject: l.Group, Role: l.Role})
				case l.User != "" && l.Group == "":
					wanted = append(wanted, client.Wanted{Kind: client.KindUser, Subject: l.User, Role: l.Role})
				default:
					return fmt.Errorf("%s: binding %d needs exactly one of group or user", file, i+1)
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			changes, err := c.ReplaceBindings(cmd.Context(), target, wanted, true)
			if err != nil {
				return err
			}
			w := cmd.ErrOrStderr()
			p := painter(w)
			if len(changes) == 0 {
				fmt.Fprintf(w, "%s already matches %s.\n", targetName(target), file)
				return nil
			}
			for _, ch := range changes {
				switch {
				case ch.From == "":
					fmt.Fprintf(w, "%s %s %s: %s\n", p.Green("+"), ch.Kind, ch.Display, ch.To)
				case ch.To == "":
					fmt.Fprintf(w, "%s %s %s: %s\n", p.Red("-"), ch.Kind, ch.Display, ch.From)
				default:
					fmt.Fprintf(w, "%s %s %s: %s -> %s\n", p.Yellow("~"), ch.Kind, ch.Display, ch.From, ch.To)
				}
			}
			if dryRun {
				return nil
			}
			if !yes {
				if file == "-" {
					return errors.New("reading the file from stdin: pass --yes to apply it")
				}
				if err := confirmWord(cmd, "yes", "Apply these changes? Type yes: "); err != nil {
					return err
				}
			}
			if _, err := c.ReplaceBindings(cmd.Context(), target, wanted, false); err != nil {
				return err
			}
			fmt.Fprintf(w, "Applied %d changes to %s.\n", len(changes), targetName(target))
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "bindings file (- for stdin)")
	cmd.Flags().StringVar(&f.defaultType, "default", "", "every application of this type, instead of one APP")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "apply without asking")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only show the changes")
	_ = cmd.MarkFlagRequired("file")
	cmd.ValidArgsFunction = g.completeApps
	return cmd
}
