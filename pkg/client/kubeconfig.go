package client

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"golang.org/x/crypto/nacl/box"
	"gopkg.in/yaml.v3"
)

// ClusterAccess is how to reach a cluster's API: nothing secret.
type ClusterAccess struct {
	Server                   string `json:"server"`
	CertificateAuthorityData string `json:"certificateAuthorityData"`
	ClusterID                string `json:"clusterId"` // aws-iam-authenticator's -i
	AdminRoleArn             string `json:"adminRoleArn"`
	Region                   string `json:"region"`
}

// KeyPair is a one-time X25519 key pair: the admin kubeconfig comes back sealed to its
// public half and only this process, holding the private half in memory, can open it.
type KeyPair struct{ public, private *[32]byte }

// NewKeyPair makes a one-time key pair.
func NewKeyPair() (KeyPair, error) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	return KeyPair{pub, priv}, err
}

// RequestKubeconfig queues a kubeconfig job: the cluster's access details and, given a key
// pair, its admin kubeconfig sealed to it. Follow the job, then read it with KubeconfigOutcome.
func (c *Client) RequestKubeconfig(ctx context.Context, stack string, keys *KeyPair) (Job, error) {
	body := map[string]string{}
	if keys != nil {
		body["publicKey"] = base64.StdEncoding.EncodeToString(keys.public[:])
	}
	b, err := jsonBody(body)
	if err != nil {
		return Job{}, err
	}
	return c.jobCall(ctx, http.MethodPost, "/v1/clusters/"+url.PathEscape(stack)+"/kubeconfig", b)
}

// KubeconfigOutcome reads a finished kubeconfig job; with keys, it opens the admin kubeconfig.
func KubeconfigOutcome(j Job, keys *KeyPair) (access ClusterAccess, adminKubeconfig string, err error) {
	var res struct {
		Access ClusterAccess `json:"access"`
		Sealed string        `json:"sealedAdminKubeconfig"`
	}
	if err := json.Unmarshal(j.Result, &res); err != nil {
		return access, "", fmt.Errorf("job %s: no kubeconfig result: %w", j.ID, err)
	}
	if keys == nil {
		return res.Access, "", nil
	}
	sealed, err := base64.StdEncoding.DecodeString(res.Sealed)
	if err != nil || res.Sealed == "" {
		return res.Access, "", fmt.Errorf("job %s carries no sealed admin kubeconfig", j.ID)
	}
	opened, ok := box.OpenAnonymous(nil, sealed, keys.public, keys.private)
	if !ok {
		return res.Access, "", fmt.Errorf("job %s: the admin kubeconfig does not open with this key", j.ID)
	}
	return res.Access, string(opened), nil
}

// IAMKubeconfig is the kubeconfig that authenticates with aws-iam-authenticator as the
// cluster admin role; awsProfile, if set, is the profile the
// token is requested with.
func IAMKubeconfig(a ClusterAccess, awsProfile string) (string, error) {
	if a.Server == "" || a.CertificateAuthorityData == "" || a.ClusterID == "" || a.AdminRoleArn == "" {
		return "", fmt.Errorf("incomplete access details: need server, CA, cluster ID and admin role")
	}
	type nameValue struct {
		Name  string `yaml:"name"`
		Value string `yaml:"value"`
	}
	env := []nameValue{{"AWS_REGION", a.Region}}
	if awsProfile != "" {
		env = append([]nameValue{{"AWS_PROFILE", awsProfile}}, env...)
	}
	user := a.ClusterID + "-iam-admin"
	kc := map[string]any{
		"apiVersion": "v1",
		"kind":       "Config",
		"clusters": []any{map[string]any{"name": a.ClusterID, "cluster": map[string]any{
			"server": a.Server, "certificate-authority-data": a.CertificateAuthorityData}}},
		"contexts": []any{map[string]any{"name": a.ClusterID, "context": map[string]any{
			"cluster": a.ClusterID, "user": user}}},
		"current-context": a.ClusterID,
		"users": []any{map[string]any{"name": user, "user": map[string]any{"exec": map[string]any{
			"apiVersion":         "client.authentication.k8s.io/v1beta1",
			"command":            "aws-iam-authenticator",
			"args":               []string{"token", "-i", a.ClusterID, "-r", a.AdminRoleArn},
			"env":                env,
			"provideClusterInfo": false,
			"interactiveMode":    "IfAvailable",
		}}}},
	}
	out, err := yaml.Marshal(kc)
	return string(out), err
}
