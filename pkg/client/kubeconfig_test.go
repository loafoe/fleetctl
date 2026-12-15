package client

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The kubeconfig for kubectl to authenticate through aws-iam-authenticator as the admin role.
func TestIAMKubeconfig(t *testing.T) {
	out, err := IAMKubeconfig(ClusterAccess{Server: "https://acme.example.com:443", CertificateAuthorityData: "Q0E=",
		ClusterID: "acme", AdminRoleArn: "arn:aws:iam::123456789012:role/acme-admin", Region: "eu-west-2"}, "sso")
	require.NoError(t, err)
	var kc struct {
		CurrentContext string `yaml:"current-context"`
		Clusters       []struct {
			Name    string            `yaml:"name"`
			Cluster map[string]string `yaml:"cluster"`
		} `yaml:"clusters"`
		Contexts []struct {
			Context map[string]string `yaml:"context"`
		} `yaml:"contexts"`
		Users []struct {
			Name string `yaml:"name"`
			User struct {
				Exec struct {
					APIVersion string              `yaml:"apiVersion"`
					Command    string              `yaml:"command"`
					Args       []string            `yaml:"args"`
					Env        []map[string]string `yaml:"env"`
				} `yaml:"exec"`
			} `yaml:"user"`
		} `yaml:"users"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(out), &kc))
	assert.Equal(t, "acme", kc.CurrentContext)
	assert.Equal(t, map[string]string{"server": "https://acme.example.com:443", "certificate-authority-data": "Q0E="}, kc.Clusters[0].Cluster)
	assert.Equal(t, map[string]string{"cluster": "acme", "user": "acme-iam-admin"}, kc.Contexts[0].Context)
	exec := kc.Users[0].User.Exec
	assert.Equal(t, "client.authentication.k8s.io/v1beta1", exec.APIVersion)
	assert.Equal(t, "aws-iam-authenticator", exec.Command)
	assert.Equal(t, []string{"token", "-i", "acme", "-r", "arn:aws:iam::123456789012:role/acme-admin"}, exec.Args)
	assert.Equal(t, []map[string]string{{"name": "AWS_PROFILE", "value": "sso"}, {"name": "AWS_REGION", "value": "eu-west-2"}}, exec.Env)

	_, err = IAMKubeconfig(ClusterAccess{Server: "x"}, "")
	assert.Error(t, err)
}
