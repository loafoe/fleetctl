package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newKubeconfigCmd(g *globals) *cobra.Command {
	var iam bool
	var file, awsProfile string
	cmd := &cobra.Command{
		Use:     "kubeconfig STACK",
		Aliases: []string{"k"},
		Short:   "Write the cluster's admin kubeconfig, or with --iam the aws-iam-authenticator one",
		Long: `Write a kubeconfig for the cluster, mode 0600.

Without --iam: the admin kubeconfig (client certificate; a credential). A worker reads it
from SSM in the cluster's account and returns it sealed to a key this command makes for
the occasion: only this process can open it, and it is never stored anywhere readable.

With --iam: a kubeconfig that authenticates with aws-iam-authenticator (which must be
installed) as the cluster admin role, from the API endpoint and CA; it holds no secret.
--aws-profile sets the AWS profile it requests tokens with. Pass one native to the
cluster's own AWS account: the admin role's trust policy allows only that account's own
SSO AdministratorAccess sessions by default (the spec's clusterAdminArn changes it),
so assuming it from another account's session fails with AccessDenied on sts:AssumeRole.`,
		Example: "  fleetctl clusters kubeconfig acme\n" +
			"  fleetctl clusters kubeconfig acme --iam --aws-profile my-sso-profile\n" +
			"  KUBECONFIG=<(fleetctl clusters kubeconfig acme -f -) kubectl get nodes",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			stack := args[0]
			if file == "" {
				file = "kubeconfig-" + stack + ".yaml"
				if iam {
					file = "kubeconfig-" + stack + "-iam.yaml"
				}
			}
			c, err := g.client()
			if err != nil {
				return err
			}
			var keys *client.KeyPair
			if !iam {
				kp, err := client.NewKeyPair()
				if err != nil {
					return err
				}
				keys = &kp
			}
			j, err := c.RequestKubeconfig(cmd.Context(), stack, keys)
			if err != nil {
				return err
			}
			errOut := cmd.ErrOrStderr()
			fmt.Fprintf(errOut, "Fetching the kubeconfig of %s (job %s)...\n", stack, j.ID)
			done, err := c.FollowJob(cmd.Context(), j.ID, io.Discard, followInterval)
			if err != nil {
				return err
			}
			if done.Status == client.StatusFailed {
				return fmt.Errorf("job %s failed: %s", done.ID, done.Error)
			}
			access, admin, err := client.KubeconfigOutcome(done, keys)
			if err != nil {
				return err
			}
			content := admin
			if iam {
				if content, err = client.IAMKubeconfig(access, awsProfile); err != nil {
					return err
				}
			}
			if file == "-" {
				_, err := io.WriteString(cmd.OutOrStdout(), content)
				return err
			}
			if err := writePrivate(file, content); err != nil {
				return err
			}
			abs, _ := filepath.Abs(file)
			fmt.Fprintf(errOut, "Saved to %s (mode 0600). Use it with: export KUBECONFIG=%s\n", file, abs)
			if iam {
				fmt.Fprintf(errOut, "It runs aws-iam-authenticator as %s; that binary must be on PATH.\n", access.AdminRoleArn)
				if awsProfile == "" {
					fmt.Fprintf(errOut, "Warning: no --aws-profile given. That role's trust policy only allows account %s's "+
						"own SSO AdministratorAccess sessions by default: if kubectl's ambient AWS credentials are for a "+
						"different account, aws-iam-authenticator will fail with AccessDenied on sts:AssumeRole. Pass "+
						"--aws-profile naming a profile native to that account to bake it into this kubeconfig.\n", arnAccount(access.AdminRoleArn))
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&iam, "iam", false, "the aws-iam-authenticator kubeconfig instead of the admin one")
	cmd.Flags().StringVarP(&file, "file", "f", "", "where to write it (default kubeconfig-STACK[-iam].yaml; - for stdout)")
	cmd.Flags().StringVar(&awsProfile, "aws-profile", "", "with --iam: the AWS profile aws-iam-authenticator uses")
	return cmd
}

// arnAccount is the account ID segment of an IAM ARN (arn:aws:iam::<account>:role/...).
func arnAccount(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) < 5 {
		return ""
	}
	return parts[4]
}

// writePrivate writes content readable by the owner only, also when the file exists.
func writePrivate(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := io.WriteString(f, content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
