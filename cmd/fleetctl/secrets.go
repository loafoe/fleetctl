package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newSecretsCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "secrets",
		Aliases: []string{"s"},
		Short:   "The cluster's secret parameters",
		Long: `The program's secret parameters live outside the spec. By default it generates them (a
random cluster token, a TLS key for the OIDC issuer) and keeps them encrypted in the stack;
setting one replaces the generated value, unsetting one makes the program generate a new
one. Either way it is a rotation: the next up applies it, and the running master keeps the
old value until it is replaced, so apply it together with a masterRevision bump.

Values are read from stdin or a file, never from the command line, and never shown.`,
	}

	list := &cobra.Command{
		Use:     "list STACK",
		Aliases: []string{"li", "l"},
		Short:   "Show which secret parameters the stack sets and which are generated",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			secrets, err := c.ListSecrets(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"secrets": secrets}, "table", func(t *table) {
				t.Header("NAME", "SOURCE")
				for _, s := range secrets {
					t.Row(t.p.Bold(s.Name), t.p.State(s.Source))
				}
			})
		},
	}

	var fromFile string
	var setDetach bool
	set := &cobra.Command{
		Use:     "set STACK NAME [--from-file FILE]",
		Aliases: []string{"s"},
		Short:   "Set a secret parameter (rotates it on the next up)",
		Long: `Set a secret parameter. The value comes from --from-file, else stdin: piped, or typed
without echo at a terminal. A trailing newline is dropped.`,
		Example: "  fleetctl clusters secrets list acme\n  openssl rand -hex 32 | fleetctl clusters secrets set acme NAME",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			value, err := readSecret(cmd, fromFile, args[1])
			if err != nil {
				return err
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			j, note, err := c.SetSecret(cmd.Context(), args[0], args[1], value)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "%s %s.\n", painter(cmd.ErrOrStderr()).Yellow("Note:"), note)
			return g.queued(cmd, c, j, !setDetach)
		},
	}
	set.Flags().StringVar(&fromFile, "from-file", "", "read the value from this file")
	set.Flags().BoolVar(&setDetach, "detach", false, "queue the job and return instead of following it")

	var yes, unsetDetach bool
	unset := &cobra.Command{
		Use:     "unset STACK NAME",
		Aliases: []string{"u"},
		Short:   "Remove a secret parameter: the program generates a new value on the next up",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				if err := confirmWord(cmd, args[1], fmt.Sprintf("Unsetting %s makes the next up generate a new value. Type %s to confirm: ", args[1], args[1])); err != nil {
					return err
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			j, note, err := c.SetSecret(cmd.Context(), args[0], args[1], "")
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "%s %s.\n", painter(cmd.ErrOrStderr()).Yellow("Note:"), note)
			return g.queued(cmd, c, j, !unsetDetach)
		},
	}
	unset.Flags().BoolVar(&yes, "yes", false, "don't ask for confirmation")
	unset.Flags().BoolVar(&unsetDetach, "detach", false, "queue the job and return instead of following it")

	cmd.AddCommand(list, set, unset)
	return cmd
}

// readSecret reads a secret value from a file, a terminal (no echo) or piped stdin.
func readSecret(cmd *cobra.Command, file, name string) (string, error) {
	var raw []byte
	var err error
	switch f, isFile := cmd.InOrStdin().(*os.File); {
	case file != "":
		raw, err = os.ReadFile(file)
	case isFile && term.IsTerminal(int(f.Fd())):
		fmt.Fprintf(cmd.ErrOrStderr(), "Value for %s (not echoed): ", name)
		raw, err = term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(cmd.ErrOrStderr())
	default:
		raw, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), 64<<10))
	}
	if err != nil {
		return "", err
	}
	value := strings.TrimRight(string(raw), "\r\n")
	if value == "" {
		return "", errors.New("empty value: to go back to a generated value, use unset")
	}
	if bytes.ContainsAny([]byte(value), "\x00") {
		return "", errors.New("the value contains a NUL byte")
	}
	return value, nil
}
