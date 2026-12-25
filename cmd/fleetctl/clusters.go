package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newClustersCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "clusters", Aliases: []string{"cluster", "cl", "c"}, Short: "Create, update, preview and destroy clusters"}

	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"li", "l"},
		Short:   "List clusters",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			cs, err := c.ListClusters(cmd.Context())
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"clusters": cs}, "table", func(t *table) {
				t.Header("STACK", "ACCOUNT", "REGION", "FQDN", "VERSION", "STATE", "PROTECTED", "UPDATED")
				for _, cl := range cs {
					var s struct {
						Region      string `json:"region"`
						ClusterFQDN string `json:"clusterFqdn"`
					}
					_ = json.Unmarshal(cl.Spec, &s)
					t.Row(t.p.Bold(cl.Stack), cl.AccountID, orDash(s.Region), orDash(s.ClusterFQDN), controlPlaneVersion(t.p, cl),
						t.p.State(clusterState(cl)), protectedCell(t.p, cl), t.p.Dim(age(cl.UpdatedAt)))
				}
			})
		},
	}

	var specOnly bool
	get := &cobra.Command{
		Use:     "get STACK",
		Aliases: []string{"g"},
		Short:   "Show a cluster's spec, outputs and recent jobs",
		Long: `Show a cluster's spec, outputs and recent jobs. With --spec, only the spec, in a form
apply and preview -f take back: export, edit, preview, apply.`,
		Example: "  fleetctl clusters get acme --spec > acme.yaml",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			d, err := c.GetCluster(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if !specOnly {
				return g.print(cmd, d, "yaml", nil)
			}
			spec, err := editableSpec(d.Cluster.Spec)
			if err != nil {
				return err
			}
			if _, ok := spec["deployerRoleArn"]; ok && spec["deployerExternalId"] == nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "Note: this spec sets its own deployer role; its external ID is not shown. Add deployerExternalId before applying it.")
			}
			return g.print(cmd, spec, "yaml", nil)
		},
	}
	get.Flags().BoolVar(&specOnly, "spec", false, "print only the spec, ready to edit and apply")

	var file string
	var applyDetach bool
	apply := &cobra.Command{
		Use:     "apply STACK -f SPEC",
		Aliases: []string{"a"},
		Short:   "Create or update a cluster from a spec file, and run up",
		Long: `Store the spec (YAML or JSON; "-" reads stdin) as the cluster's desired state and
queue an up job, followed until it finishes (--detach only queues it). The server validates
the spec; "fleetctl clusters get STACK --spec" shows an existing one. The cluster's
account must be registered and onboarded.

Its resourcePrefix (within the account) and clusterFqdn (anywhere) name the cluster's AWS
resources, so the server refuses names another live cluster has: a spec exported from one
cluster creates another only once the first is destroyed, or with those two changed.

Quote values that look like numbers: accountId: "123456789012".`,
		Example: "  fleetctl clusters apply acme -f acme.yaml",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			spec, err := readSpec(file, cmd.InOrStdin())
			if err != nil {
				return err
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			_, j, err := c.PutCluster(cmd.Context(), args[0], spec)
			if err != nil {
				return specError(err)
			}
			return g.queued(cmd, c, j, !applyDetach)
		},
	}
	apply.Flags().StringVarP(&file, "file", "f", "", "spec file, YAML or JSON (- for stdin)")
	apply.Flags().BoolVar(&applyDetach, "detach", false, "queue the up and return instead of following it")
	_ = apply.MarkFlagRequired("file")

	var previewDetach bool
	var previewFile string
	preview := &cobra.Command{
		Use:     "preview STACK [-f SPEC]",
		Aliases: []string{"pre"}, // not "p": ambiguous with protect/prune
		Short:   "Preview what an up would change, of the stored spec or a proposed one",
		Long: `Preview what an up would change. Without -f, of the cluster's stored spec; with -f, of a
proposed spec (YAML or JSON, as apply takes it) without storing it: check a change, then
apply the same file.

Like clusters up, it follows the preview's log until it finishes (and exits non-zero if it
failed); --detach only queues it.`,
		Example: "  fleetctl clusters get acme --spec > acme.yaml   # edit it\n" +
			"  fleetctl clusters preview acme -f acme.yaml\n" +
			"  fleetctl clusters apply acme -f acme.yaml",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var spec json.RawMessage
			if previewFile != "" {
				var err error
				if spec, err = readSpec(previewFile, cmd.InOrStdin()); err != nil {
					return err
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			var j client.Job
			if spec != nil {
				j, err = c.PreviewClusterSpec(cmd.Context(), args[0], spec)
			} else {
				j, err = c.PreviewCluster(cmd.Context(), args[0])
			}
			if err != nil {
				return specError(err)
			}
			return g.queued(cmd, c, j, !previewDetach)
		},
	}
	preview.Flags().StringVarP(&previewFile, "file", "f", "", "a proposed spec to preview instead of the stored one (- for stdin)")
	preview.Flags().BoolVar(&previewDetach, "detach", false, "queue the preview and return instead of following it")

	var bootstrapDetach bool
	bootstrapCmd := &cobra.Command{
		Use:     "bootstrap STACK",
		Aliases: []string{"bo"}, // not "b": ambiguous with bump
		Short:   "Render the cluster's bootstrap set and report each phase (applies nothing)",
		Long: `Render the cluster's bootstrap set the way its master builds it at first boot (Cilium,
Argo CD and Crossplane through their charts, the EnvironmentConfig, the post-Crossplane
kustomization), from the inputs the master reads, and report each phase's resources. Nothing is
applied: it shows the set still renders, charts reachable and values valid, for instance before
a masterRevision bump.`,
		Example: "  fleetctl clusters bootstrap acme",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			j, err := c.BootstrapCluster(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return g.queued(cmd, c, j, !bootstrapDetach)
		},
	}
	bootstrapCmd.Flags().BoolVar(&bootstrapDetach, "detach", false, "queue the job and return instead of following it")

	var yes, destroyDetach bool
	destroy := &cobra.Command{
		Use:     "destroy STACK",
		Aliases: []string{"d"},
		Short:   "Destroy a cluster and everything it created",
		Long: `Queue a destroy job: the stack's resources plus what the cluster's controllers created
outside Pulumi (load balancers, Karpenter nodes, volumes, DNS records). Asks you to type the stack name
unless --yes is given; without a terminal, --yes is required.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stack := args[0]
			if !yes {
				if err := confirm(cmd, stack); err != nil {
					return err
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			j, err := c.DestroyCluster(cmd.Context(), stack)
			if err != nil {
				return err
			}
			return g.queued(cmd, c, j, !destroyDetach)
		},
	}
	destroy.Flags().BoolVar(&yes, "yes", false, "don't ask for confirmation")
	destroy.Flags().BoolVar(&destroyDetach, "detach", false, "queue the destroy and return instead of following it")

	var redeployYes, redeployDetach bool
	redeploy := &cobra.Command{
		Use:     "redeploy STACK",
		Aliases: []string{"r"},
		Short:   "Bring a deleted cluster back from its stored spec",
		Long: `Queue an up job against the spec already stored for STACK: nothing to resend, nothing
to re-type. Only works on a currently-deleted cluster (409 otherwise, including a second
redeploy once the first has revived it), and refuses the same way a PUT would if another live
cluster has since taken its resourcePrefix or clusterFqdn. Asks you to type the stack name
unless --yes is given; without a terminal, --yes is required.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stack := args[0]
			if !redeployYes {
				if err := confirmWord(cmd, stack, fmt.Sprintf("This redeploys cluster %s from its stored spec. Type the stack name to confirm: ", stack)); err != nil {
					return err
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			j, err := c.RedeployCluster(cmd.Context(), stack)
			if err != nil {
				return err
			}
			return g.queued(cmd, c, j, !redeployDetach)
		},
	}
	redeploy.Flags().BoolVar(&redeployYes, "yes", false, "don't ask for confirmation")
	redeploy.Flags().BoolVar(&redeployDetach, "detach", false, "queue the redeploy and return instead of following it")

	var pruneYes bool
	prune := &cobra.Command{
		Use:     "prune STACK",
		Aliases: []string{"pru"}, // not "p"/"pr": ambiguous with preview/protect
		Short:   "Permanently remove a deleted cluster's stored spec",
		Long: `Permanently remove STACK's row and stored spec from the fleetcom API: irreversible, and
unlike destroy (which only soft-deletes), forfeits redeploy for STACK for good - a cluster
created under that name again starts from a fresh spec. Only works on a currently-deleted
cluster with nothing queued or running for it (409 otherwise). Asks you to type the stack name
unless --yes is given; without a terminal, --yes is required.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stack := args[0]
			if !pruneYes {
				if err := confirmWord(cmd, stack, fmt.Sprintf("This permanently removes cluster %s's stored spec; it can never be redeployed again. Type the stack name to confirm: ", stack)); err != nil {
					return err
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			if err := c.PruneCluster(cmd.Context(), stack); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s pruned: its stored spec is gone\n", stack)
			return nil
		},
	}
	prune.Flags().BoolVar(&pruneYes, "yes", false, "don't ask for confirmation")

	protect := &cobra.Command{
		Use:     "protect STACK",
		Aliases: []string{"pro"}, // not "p"/"pr": ambiguous with preview/prune
		Short:   "Protect a cluster from deletion",
		Long:    "Protect a cluster from deletion: destroy refuses it (409) until unprotect is run.",
		Args:    cobra.ExactArgs(1),
		RunE:    setDeletionProtectionRunE(g, true),
	}
	unprotect := &cobra.Command{
		Use:     "unprotect STACK",
		Aliases: []string{"un"}, // not "u": ambiguous with up
		Short:   "Allow a cluster to be deleted again",
		Args:    cobra.ExactArgs(1),
		RunE:    setDeletionProtectionRunE(g, false),
	}

	var importFile string
	imp := &cobra.Command{
		Use:     "import STACK -f STACK_FILE",
		Aliases: []string{"i"},
		Short:   "Adopt a stack created outside the API",
		Long: `Hand an existing stack to the API: its Pulumi.<stack>.yaml goes into the API's database
and the server derives the spec from its config, refusing anything that would not round-trip
exactly. The stack's account must be imported first, and the stack must already deploy
through that account's deployer role. Machine-local settings such as aws:profile are dropped
from the stored copy. Nothing runs: check the result with a preview, which should show no
resource changes.

From then on the API's copy is the one that counts: change the cluster with
fleetctl clusters apply, or the next API job undoes local edits.`,
		Example: "  fleetctl clusters import acme -f Pulumi.acme.yaml\n  fleetctl clusters preview acme",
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
			res, err := c.ImportCluster(cmd.Context(), args[0], raw)
			if err != nil {
				return err
			}
			return g.imported(cmd, res, "cluster "+res.Cluster.Stack,
				"check it: fleetctl clusters preview "+res.Cluster.Stack+" (expect no resource changes)")
		},
	}
	imp.Flags().StringVarP(&importFile, "file", "f", "", "the stack's Pulumi.<stack>.yaml (- for stdin)")
	_ = imp.MarkFlagRequired("file")

	cmd.AddCommand(list, get, apply, preview, bootstrapCmd, destroy, redeploy, prune, protect, unprotect, imp, newSecretsCmd(g), newUpCmd(g), newKubeconfigCmd(g), newBumpCmd(g), newClusterAccessCmd(g))
	return cmd
}

// setDeletionProtectionRunE sets or clears deletion protection and reports the result; no job
// is queued, since there is nothing to apply.
func setDeletionProtectionRunE(g *globals, protected bool) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		c, err := g.client()
		if err != nil {
			return err
		}
		cl, err := c.SetDeletionProtection(cmd.Context(), args[0], protected)
		if err != nil {
			return err
		}
		verb := "protected from deletion"
		if !protected {
			verb = "no longer protected from deletion"
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s is %s\n", cl.Stack, verb)
		return nil
	}
}

// specError adds a hint to the server's complaint about a YAML number where it wants text.
func specError(err error) error {
	if client.IsStatus(err, http.StatusBadRequest) && strings.Contains(err.Error(), "cannot unmarshal number") {
		return fmt.Errorf("%w\n(YAML read a value as a number: quote it, e.g. accountId: \"123456789012\")", err)
	}
	return err
}

// editableSpec is a spec as GET returns it, minus the external ID placeholder, which the
// server refuses on the way back in.
func editableSpec(raw json.RawMessage) (map[string]any, error) {
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("decoding the spec: %w", err)
	}
	if spec["deployerExternalId"] == "[redacted]" {
		delete(spec, "deployerExternalId")
	}
	return spec, nil
}

// readFile reads a file, or stdin for "-".
func readFile(file string, stdin io.Reader) ([]byte, error) {
	if file == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(file)
}

// readSpec reads a YAML or JSON spec and returns it as JSON, the form the API takes.
func readSpec(file string, stdin io.Reader) (json.RawMessage, error) {
	raw, err := readFile(file, stdin)
	if err != nil {
		return nil, err
	}
	var doc any // JSON is YAML, so one decoder reads both
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if _, ok := doc.(map[string]any); !ok {
		return nil, fmt.Errorf("%s: the spec must be a mapping of fields", file)
	}
	return json.Marshal(doc)
}

// confirm makes the user type the stack name before a destroy.
func confirm(cmd *cobra.Command, stack string) error {
	return confirmWord(cmd, stack, fmt.Sprintf("This destroys cluster %s and everything in it. Type the stack name to confirm: ", stack))
}

// confirmWord makes the user type word; it refuses outright without a terminal.
func confirmWord(cmd *cobra.Command, word, prompt string) error {
	f, ok := cmd.InOrStdin().(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return errors.New("not a terminal: pass --yes to go ahead without confirmation")
	}
	fmt.Fprint(cmd.ErrOrStderr(), prompt)
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if strings.TrimSpace(line) != word {
		return errors.New("confirmation did not match; nothing was changed")
	}
	return nil
}

// clusterState is a cluster's state in lists: deleted, active, or what an up or destroy is
// doing to it, running or queued behind other jobs. Jobs that change nothing (previews,
// kubeconfigs, secrets) leave it active.
func clusterState(cl client.Cluster) string {
	if cl.DeletedAt != nil {
		return "deleted"
	}
	if cl.Activity == nil {
		return "active"
	}
	var verb string
	switch cl.Activity.Kind {
	case "up":
		verb = "updating"
		if len(cl.Outputs) == 0 { // never applied, or applied and destroyed since
			verb = "creating"
		}
	case "destroy":
		verb = "destroying"
	default:
		return "active"
	}
	if cl.Activity.Status == "queued" {
		return verb + " (queued)"
	}
	return verb
}

// protectedCell shows whether a live cluster is deletion-protected; blank once deleted, since
// protection is moot (and a destroy only runs once it was cleared, so it would be).
func protectedCell(p paint, cl client.Cluster) string {
	if cl.DeletedAt != nil || !cl.DeletionProtected {
		return orDash("")
	}
	return p.State("yes")
}

// controlPlaneVersion is the cluster's API server version as the fleetcom API last saw it:
// marked when that is not current (the last check failed) or the server was not ready.
func controlPlaneVersion(p paint, cl client.Cluster) string {
	cp, ok := cl.Status.ControlPlane()
	if !ok || cl.DeletedAt != nil {
		return p.Dim("-")
	}
	switch {
	case cl.Status.Error != "":
		return cp.Version + p.Yellow(" (unreachable)")
	case !cp.Ready:
		return cp.Version + p.Yellow(" (not ready)")
	}
	return cp.Version
}
