package main

import (
	"fmt"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newAccountsCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "accounts", Aliases: []string{"account", "a"}, Short: "Register and onboard AWS accounts"}

	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"li", "l"},
		Short:   "List registered accounts",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			accts, err := c.ListAccounts(cmd.Context())
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"accounts": accts}, "table", func(t *table) {
				t.Header("ACCOUNT", "REGION", "ONBOARDED", "CREATED BY", "AGE")
				for _, a := range accts {
					t.Row(t.p.Bold(a.AccountID), a.Region, t.p.State(yesNo(a.RoleArn != "")), a.CreatedBy, t.p.Dim(age(a.CreatedAt)))
				}
			})
		},
	}

	get := &cobra.Command{
		Use:     "get ACCOUNT",
		Aliases: []string{"g"},
		Short:   "Show an account",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			a, err := c.GetAccount(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.print(cmd, a, "yaml", nil)
		},
	}

	var region, bootstrapRole string
	register := &cobra.Command{
		Use:     "register ACCOUNT --region REGION",
		Aliases: []string{"r"},
		Short:   "Register an account (or update its region and bootstrap role)",
		Long: `Register an AWS account with the fleet. The server generates the external ID the
account's deployer role will require; it is never shown. Then onboard the account.`,
		Example: "  fleetctl accounts register 123456789012 --region eu-west-2\n  fleetctl accounts onboard 123456789012",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			a, err := c.PutAccount(cmd.Context(), args[0], region, bootstrapRole)
			if err != nil {
				return err
			}
			if !g.machineOutput() {
				fmt.Fprintf(cmd.ErrOrStderr(), "Registered %s (%s). Next: fleetctl accounts onboard %s\n", a.AccountID, a.Region, a.AccountID)
				return nil
			}
			return g.print(cmd, a, "yaml", nil)
		},
	}
	register.Flags().StringVar(&region, "region", "", "the account's AWS region (required)")
	register.Flags().StringVar(&bootstrapRole, "bootstrap-role-arn", "", "role in the account to assume for onboarding (default: the workers' own identity)")
	_ = register.MarkFlagRequired("region")

	var detach bool
	onboard := &cobra.Command{
		Use:     "onboard ACCOUNT",
		Aliases: []string{"o"},
		Short:   "Install or update the account's deployer role",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			j, err := c.OnboardAccount(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.queued(cmd, c, j, !detach)
		},
	}
	onboard.Flags().BoolVar(&detach, "detach", false, "queue the job and return instead of following it")

	var importFile, importRegion, importBootstrap string
	imp := &cobra.Command{
		Use:     "import ACCOUNT -f DEPLOYER_STACK_FILE",
		Aliases: []string{"i"},
		Short:   "Adopt an account onboarded outside the API, keeping its external ID",
		Long: `Register an account whose deployer role exists already, from that role's
deployer stack file (Pulumi.deployer-<account>.yaml).

Unlike register, it keeps the external ID the role trusts, so whoever already deploys
with it keeps working. Machine-local settings such as aws:profile are dropped from the
stored copy. Nothing runs. Then import the account's clusters.`,
		Example: "  fleetctl accounts import 123456789012 -f Pulumi.deployer-123456789012.yaml",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := readFile(importFile, cmd.InOrStdin())
			if err != nil {
				return err
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			res, err := c.ImportAccount(cmd.Context(), args[0], raw, importRegion, importBootstrap)
			if err != nil {
				return err
			}
			return g.imported(cmd, res, fmt.Sprintf("account %s (deployer role %s)", res.Account.AccountID, res.Account.RoleArn),
				"import its clusters: fleetctl clusters import STACK -f Pulumi.STACK.yaml")
		},
	}
	imp.Flags().StringVarP(&importFile, "file", "f", "", "the account's deployer stack file (- for stdin)")
	imp.Flags().StringVar(&importRegion, "region", "", "override the file's aws:region")
	imp.Flags().StringVar(&importBootstrap, "bootstrap-role-arn", "", "override the file's bootstrap role (aws:assumeRoles)")
	_ = imp.MarkFlagRequired("file")

	var groupsFile string
	groups := &cobra.Command{
		Use:   "groups ACCOUNT -f GROUPS_FILE",
		Short: "Set an account's group->role bindings (replaces the full set)",
		Long: `Bind groups to an account with a role, replacing whatever bindings it had. The file
is JSON or YAML: a list of {group, role} objects, role one of viewer, operator, admin.`,
		Example: "  fleetctl accounts groups 123456789012 -f bindings.yaml",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := readFile(groupsFile, cmd.InOrStdin())
			if err != nil {
				return err
			}
			var req []client.AccountGroup
			if err := yaml.Unmarshal(raw, &req); err != nil { // JSON is YAML, so one decoder reads both
				return fmt.Errorf("%s: %w", groupsFile, err)
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			got, err := c.SetAccountGroups(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"groups": got}, "table", func(t *table) {
				t.Header("GROUP", "ROLE")
				for _, gr := range got {
					t.Row(gr.Group, gr.Role)
				}
			})
		},
	}
	groups.Flags().StringVarP(&groupsFile, "file", "f", "", "bindings file, JSON or YAML (- for stdin)")
	_ = groups.MarkFlagRequired("file")

	cmd.AddCommand(list, get, register, onboard, imp, groups)
	return cmd
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
