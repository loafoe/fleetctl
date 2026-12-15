// Package client is a Go client for the fleetcom API, used by fleetctl. Cluster specs travel
// as raw JSON, which the server validates; the other types carry the fields callers read.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Job statuses, as the server reports them.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
)

// Account is an AWS account the fleet manages.
type Account struct {
	AccountID        string    `json:"accountId"`
	Region           string    `json:"region"`
	BootstrapRoleArn string    `json:"bootstrapRoleArn,omitempty"`
	RoleArn          string    `json:"roleArn,omitempty"` // set once onboarded
	CreatedBy        string    `json:"createdBy"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
	// Groups is this account's group->role bindings; set only for a caller with a global role.
	Groups []AccountGroup `json:"groups,omitempty"`
}

// AccountGroup is a group's role on one account.
type AccountGroup struct {
	Group string `json:"group"`
	Role  string `json:"role"`
}

// AccountRole names an account and the caller's role on it (GET /v1/me's accounts list).
type AccountRole struct {
	AccountID string `json:"accountId"`
	Role      string `json:"role"`
}

// Cluster is a cluster stack and its desired state.
type Cluster struct {
	Stack     string          `json:"stack"`
	AccountID string          `json:"accountId"`
	Spec      json.RawMessage `json:"spec"`
	Outputs   json.RawMessage `json:"outputs,omitempty"`
	SpecHash  string          `json:"specHash,omitempty"`
	DeletedAt *time.Time      `json:"deletedAt,omitempty"`
	// DeletionProtected refuses DestroyCluster until cleared with SetDeletionProtection.
	DeletionProtected bool      `json:"deletionProtected"`
	CreatedBy         string    `json:"createdBy"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
	// Activity is the cluster's running job, else its oldest queued one (lists only)
	Activity *JobRef `json:"activity,omitempty"`
	// Status is what the fleetcom API last observed of the running cluster through its API
	// server, nil before the first check
	Status *ClusterStatus `json:"status,omitempty"`
}

// ClusterStatus is what the fleetcom API's workers last observed of a cluster.
type ClusterStatus struct {
	// Observed is passed through as the API sent it, newer fields included; ControlPlane
	// reads the part this client knows
	Observed   json.RawMessage `json:"observed,omitempty"`
	ObservedAt *time.Time      `json:"observedAt,omitempty"` // of Observed: the last good check
	CheckedAt  *time.Time      `json:"checkedAt,omitempty"`  // the last check, good or not
	Error      string          `json:"error,omitempty"`      // why the last check failed
}

// ControlPlane is the cluster's API server as it last answered.
type ControlPlane struct {
	Version  string `json:"version"` // e.g. v1.37.2
	Platform string `json:"platform"`
	Ready    bool   `json:"ready"`
	Endpoint string `json:"endpoint"`
}

// ControlPlane is the last good observation of the cluster's API server; ok is false when
// there is none yet.
func (s *ClusterStatus) ControlPlane() (cp ControlPlane, ok bool) {
	if s == nil || len(s.Observed) == 0 {
		return cp, false
	}
	var o struct {
		ControlPlane ControlPlane `json:"controlPlane"`
	}
	if json.Unmarshal(s.Observed, &o) != nil || o.ControlPlane.Version == "" {
		return cp, false
	}
	return o.ControlPlane, true
}

// JobRef names a job and where it is.
type JobRef struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

// Job is one queued or executed operation on a stack.
type Job struct {
	ID          string          `json:"id"`
	Stack       string          `json:"stack"`
	Kind        string          `json:"kind"`
	Status      string          `json:"status"`
	RequestedBy string          `json:"requestedBy"`
	Error       string          `json:"error,omitempty"`
	Log         string          `json:"log,omitempty"`
	LogOffset   int             `json:"logOffset,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	Worker      string          `json:"worker,omitempty"`
	CreatedAt   time.Time       `json:"createdAt"`
	StartedAt   *time.Time      `json:"startedAt,omitempty"`
	FinishedAt  *time.Time      `json:"finishedAt,omitempty"`
	Proposed    bool            `json:"proposed,omitempty"`   // a preview of a spec not stored
	SecretName  string          `json:"secretName,omitempty"` // secret jobs
}

// SecretParameter is whether a secret parameter is the program's generated value or one
// the stack sets.
type SecretParameter struct {
	Name   string `json:"name"`
	Source string `json:"source"` // generated or configured
}

// Done reports whether the job has finished, either way.
func (j Job) Done() bool { return j.Status == StatusSucceeded || j.Status == StatusFailed }

// ClusterDetail is GET /v1/clusters/{stack}: the cluster and its latest jobs.
type ClusterDetail struct {
	Cluster    Cluster `json:"cluster"`
	RecentJobs []Job   `json:"recentJobs"`
}

// ImportResult is what an import adopted and what it changed in the stack file.
type ImportResult struct {
	Account *Account `json:"account,omitempty"`
	Cluster *Cluster `json:"cluster,omitempty"`
	// Removed: machine-local config dropped from the stored file (aws:profile)
	Removed []string `json:"removed"`
	// Unmapped: config outside the spec, kept in the file as it is (clusters)
	Unmapped []string `json:"unmapped,omitempty"`
	Warnings []string `json:"warnings"`
}

// LoginConfig is GET /auth/config: how to obtain a token the API accepts.
type LoginConfig struct {
	Issuer      string `json:"issuer"`
	ClientID    string `json:"clientId"`
	GroupsClaim string `json:"groupsClaim"`
	// Scopes the server needs on top of the client's own (federated:id when it checks connectors)
	Scopes []string `json:"scopes,omitempty"`
	// AllowedConnectors the identity must come through (dex), when the server checks them
	AllowedConnectors []string `json:"allowedConnectors,omitempty"`
}

// Me is GET /v1/me: the caller's own resolved role and permissions.
type Me struct {
	Name        string        `json:"name"`
	Groups      []string      `json:"groups"`
	Role        string        `json:"role"`
	Permissions []string      `json:"permissions"`
	Accounts    []AccountRole `json:"accounts"`
}

// Me fetches the caller's own resolved role and permissions.
func (c *Client) Me(ctx context.Context) (Me, error) {
	var me Me
	err := c.do(ctx, http.MethodGet, "/v1/me", nil, &me)
	return me, err
}

// Error is a non-2xx API response.
type Error struct {
	StatusCode int
	Message    string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", http.StatusText(e.StatusCode), e.Message)
}

// IsStatus reports whether err is an API error with the given HTTP status.
func IsStatus(err error, code int) bool {
	var e *Error
	return errors.As(err, &e) && e.StatusCode == code
}

// TokenFunc returns the bearer token for a request.
type TokenFunc func(ctx context.Context) (string, error)

// Client calls one fleetcom API server.
type Client struct {
	BaseURL string
	Token   TokenFunc // nil sends no Authorization header
	HTTP    *http.Client
}

// New returns a client for the server at baseURL.
func New(baseURL string, token TokenFunc) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Token: token,
		HTTP: &http.Client{Timeout: 60 * time.Second}}
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != nil {
		tok, err := c.Token(ctx)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Error == "" {
			e.Error = strings.TrimSpace(string(raw))
		}
		return &Error{StatusCode: resp.StatusCode, Message: e.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s: decoding response: %w", method, path, err)
	}
	return nil
}

func jsonBody(v any) (io.Reader, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(b), nil
}

// LoginConfig fetches the server's login settings; no token needed.
func (c *Client) LoginConfig(ctx context.Context) (LoginConfig, error) {
	var lc LoginConfig
	err := c.do(ctx, http.MethodGet, "/auth/config", nil, &lc)
	if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
		return lc, fmt.Errorf("%s does not publish /auth/config (older server?): pass --issuer and --client-id", c.BaseURL)
	}
	return lc, err
}

// --- accounts ---

// ListAccounts returns every registered account.
func (c *Client) ListAccounts(ctx context.Context) ([]Account, error) {
	var out struct {
		Accounts []Account `json:"accounts"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/accounts", nil, &out)
	return out.Accounts, err
}

// GetAccount returns one account.
func (c *Client) GetAccount(ctx context.Context, id string) (Account, error) {
	var a Account
	err := c.do(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(id), nil, &a)
	return a, err
}

// PutAccount registers an account, or updates its region and bootstrap role.
func (c *Client) PutAccount(ctx context.Context, id, region, bootstrapRoleArn string) (Account, error) {
	body, err := jsonBody(map[string]string{"region": region, "bootstrapRoleArn": bootstrapRoleArn})
	if err != nil {
		return Account{}, err
	}
	var a Account
	err = c.do(ctx, http.MethodPut, "/v1/accounts/"+url.PathEscape(id), body, &a)
	return a, err
}

// SetAccountGroups replaces an account's full set of group->role bindings. Global-role-only
// server-side.
func (c *Client) SetAccountGroups(ctx context.Context, accountID string, groups []AccountGroup) ([]AccountGroup, error) {
	body, err := jsonBody(map[string]any{"groups": groups})
	if err != nil {
		return nil, err
	}
	var out struct {
		Groups []AccountGroup `json:"groups"`
	}
	err = c.do(ctx, http.MethodPut, "/v1/accounts/"+url.PathEscape(accountID)+"/groups", body, &out)
	return out.Groups, err
}

// OnboardAccount queues the job that installs the account's deployer role.
func (c *Client) OnboardAccount(ctx context.Context, id string) (Job, error) {
	return c.jobCall(ctx, http.MethodPost, "/v1/accounts/"+url.PathEscape(id)+"/onboard", nil)
}

// ImportAccount adopts an account onboarded outside the API from its
// deployer stack file, keeping the deployer role's external ID. bootstrapRoleArn and
// region may be empty: they default to what the file says.
func (c *Client) ImportAccount(ctx context.Context, id string, stackConfig []byte, region, bootstrapRoleArn string) (ImportResult, error) {
	body, err := jsonBody(map[string]string{"stackConfig": string(stackConfig), "region": region, "bootstrapRoleArn": bootstrapRoleArn})
	if err != nil {
		return ImportResult{}, err
	}
	var res ImportResult
	err = c.do(ctx, http.MethodPost, "/v1/accounts/"+url.PathEscape(id)+"/import", body, &res)
	return res, err
}

// --- clusters ---

// ImportCluster adopts a stack created outside the API from its stack file; the
// server derives the spec. Nothing runs.
func (c *Client) ImportCluster(ctx context.Context, stack string, stackConfig []byte) (ImportResult, error) {
	body, err := jsonBody(map[string]string{"stackConfig": string(stackConfig)})
	if err != nil {
		return ImportResult{}, err
	}
	var res ImportResult
	err = c.do(ctx, http.MethodPost, "/v1/clusters/"+url.PathEscape(stack)+"/import", body, &res)
	return res, err
}

// ListClusters returns every cluster, deleted ones included.
func (c *Client) ListClusters(ctx context.Context) ([]Cluster, error) {
	var out struct {
		Clusters []Cluster `json:"clusters"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/clusters", nil, &out)
	return out.Clusters, err
}

// GetCluster returns a cluster and its recent jobs.
func (c *Client) GetCluster(ctx context.Context, stack string) (ClusterDetail, error) {
	var d ClusterDetail
	err := c.do(ctx, http.MethodGet, "/v1/clusters/"+url.PathEscape(stack), nil, &d)
	return d, err
}

// PutCluster stores spec (cluster.Spec as JSON) for stack and queues an up job.
func (c *Client) PutCluster(ctx context.Context, stack string, spec json.RawMessage) (Cluster, Job, error) {
	var out struct {
		Cluster Cluster `json:"cluster"`
		Job     Job     `json:"job"`
	}
	err := c.do(ctx, http.MethodPut, "/v1/clusters/"+url.PathEscape(stack), bytes.NewReader(spec), &out)
	return out.Cluster, out.Job, err
}

// PreviewCluster queues a preview job of the stored spec.
// BootstrapCluster queues a bootstrap job: the cluster's bootstrap set rendered from the inputs
// its master reads, each phase reported in the job's log and result. It applies nothing.
func (c *Client) BootstrapCluster(ctx context.Context, stack string) (Job, error) {
	return c.jobCall(ctx, http.MethodPost, "/v1/clusters/"+url.PathEscape(stack)+"/bootstrap", nil)
}

func (c *Client) PreviewCluster(ctx context.Context, stack string) (Job, error) {
	return c.jobCall(ctx, http.MethodPost, "/v1/clusters/"+url.PathEscape(stack)+"/preview", nil)
}

// UpCluster queues an up of the stored spec. With ifSpecHash (a preview's PreviewOutcome)
// only of that spec: the server refuses (409) if it has changed since, and the job fails
// without applying anything if it changes before the job runs.
func (c *Client) UpCluster(ctx context.Context, stack, ifSpecHash string) (Job, error) {
	var body io.Reader
	if ifSpecHash != "" {
		var err error
		if body, err = jsonBody(map[string]string{"ifSpecHash": ifSpecHash}); err != nil {
			return Job{}, err
		}
	}
	return c.jobCall(ctx, http.MethodPost, "/v1/clusters/"+url.PathEscape(stack)+"/up", body)
}

// PreviewOutcome reads a finished preview job: Pulumi's change counts by operation and the
// hash of the spec it previewed.
func PreviewOutcome(j Job) (changes map[string]int, specHash string, err error) {
	var res struct {
		Summary  string `json:"summary"`
		SpecHash string `json:"specHash"`
	}
	if err := json.Unmarshal(j.Result, &res); err != nil {
		return nil, "", fmt.Errorf("job %s: no preview result: %w", j.ID, err)
	}
	changes = map[string]int{}
	for _, part := range strings.Fields(res.Summary) { // "same=172 update=2"
		op, n, ok := strings.Cut(part, "=")
		if count, err := strconv.Atoi(n); ok && err == nil {
			changes[op] = count
		}
	}
	return changes, res.SpecHash, nil
}

// HasChanges reports whether a preview's change counts touch anything.
func HasChanges(changes map[string]int) bool {
	for op, n := range changes {
		if n > 0 && op != "same" && op != "read" {
			return true
		}
	}
	return false
}

// PreviewClusterSpec queues a preview of a proposed spec (cluster.Spec as JSON): what
// applying it would change. Nothing is stored.
func (c *Client) PreviewClusterSpec(ctx context.Context, stack string, spec json.RawMessage) (Job, error) {
	body, err := jsonBody(map[string]json.RawMessage{"spec": spec})
	if err != nil {
		return Job{}, err
	}
	j, err := c.jobCall(ctx, http.MethodPost, "/v1/clusters/"+url.PathEscape(stack)+"/preview", body)
	if err == nil && !j.Proposed {
		// A server from before proposed previews ignores the body and previews the stored spec
		return j, fmt.Errorf("the server queued a preview of the stored spec (job %s), not of this one: it predates proposed previews (v0.47.0)", j.ID)
	}
	return j, err
}

// ListSecrets shows which secret parameters the stack sets and which are generated.
func (c *Client) ListSecrets(ctx context.Context, stack string) ([]SecretParameter, error) {
	var out struct {
		Secrets []SecretParameter `json:"secrets"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/clusters/"+url.PathEscape(stack)+"/secrets", nil, &out)
	return out.Secrets, err
}

// SetSecret queues setting a secret parameter; value "" unsets it (back to generated).
// note says what the change does to a running cluster.
func (c *Client) SetSecret(ctx context.Context, stack, name, value string) (job Job, note string, err error) {
	path := "/v1/clusters/" + url.PathEscape(stack) + "/secrets/" + url.PathEscape(name)
	var out struct {
		Job  Job    `json:"job"`
		Note string `json:"note"`
	}
	if value == "" {
		err = c.do(ctx, http.MethodDelete, path, nil, &out)
	} else {
		var body io.Reader
		if body, err = jsonBody(map[string]string{"value": value}); err != nil {
			return Job{}, "", err
		}
		err = c.do(ctx, http.MethodPut, path, body, &out)
	}
	return out.Job, out.Note, err
}

// DestroyCluster queues a destroy job; refused (409) while the cluster is deletion-protected.
func (c *Client) DestroyCluster(ctx context.Context, stack string) (Job, error) {
	return c.jobCall(ctx, http.MethodDelete, "/v1/clusters/"+url.PathEscape(stack), nil)
}

// RedeployCluster brings a deleted cluster back using its stored spec: no body. Refused (409)
// unless the cluster is currently deleted, including a second call once the first has revived it.
func (c *Client) RedeployCluster(ctx context.Context, stack string) (Job, error) {
	return c.jobCall(ctx, http.MethodPost, "/v1/clusters/"+url.PathEscape(stack)+"/redeploy", nil)
}

// PruneCluster permanently removes a deleted cluster's stored spec and row: no body, nothing
// to undo. Refused (409) unless the cluster is currently deleted with no job queued or
// running for it; forfeits RedeployCluster for the stack name for good.
func (c *Client) PruneCluster(ctx context.Context, stack string) error {
	return c.do(ctx, http.MethodDelete, "/v1/clusters/"+url.PathEscape(stack)+"/prune", nil, nil)
}

// SetDeletionProtection sets or clears a cluster's deletion protection, off by default.
func (c *Client) SetDeletionProtection(ctx context.Context, stack string, protected bool) (Cluster, error) {
	body, err := jsonBody(map[string]bool{"protected": protected})
	if err != nil {
		return Cluster{}, err
	}
	var out struct {
		Cluster Cluster `json:"cluster"`
	}
	err = c.do(ctx, http.MethodPut, "/v1/clusters/"+url.PathEscape(stack)+"/deletion-protection", body, &out)
	return out.Cluster, err
}

func (c *Client) jobCall(ctx context.Context, method, path string, body io.Reader) (Job, error) {
	var out struct {
		Job Job `json:"job"`
	}
	err := c.do(ctx, method, path, body, &out)
	return out.Job, err
}

// --- jobs ---

// ListJobs returns the latest jobs, newest first; stack "" means all stacks, limit 0 the
// server default.
func (c *Client) ListJobs(ctx context.Context, stack string, limit int) ([]Job, error) {
	q := url.Values{}
	if stack != "" {
		q.Set("stack", stack)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/jobs"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out struct {
		Jobs []Job `json:"jobs"`
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out.Jobs, err
}

// GetJob returns a job, with its log when withLog is set.
func (c *Client) GetJob(ctx context.Context, id string, withLog bool) (Job, error) {
	path := "/v1/jobs/" + url.PathEscape(id)
	if !withLog {
		path += "?log=false"
	}
	var j Job
	err := c.do(ctx, http.MethodGet, path, nil, &j)
	return j, err
}

// GetJobLogFrom returns the job with only the part of its log from byte offset on. Servers
// without ?logOffset return the whole log; this trims it, so callers see the same either way.
func (c *Client) GetJobLogFrom(ctx context.Context, id string, offset int) (Job, error) {
	path := "/v1/jobs/" + url.PathEscape(id)
	if offset > 0 {
		path += "?logOffset=" + strconv.Itoa(offset)
	}
	var j Job
	if err := c.do(ctx, http.MethodGet, path, nil, &j); err != nil {
		return j, err
	}
	if offset > 0 && j.LogOffset != offset { // the server ignored the offset
		if offset >= len(j.Log) {
			j.Log = ""
		} else {
			j.Log = j.Log[offset:]
		}
		j.LogOffset = offset
	}
	return j, nil
}

// FollowJob writes the job's log to w as it grows and returns the finished job. It polls
// every interval (default 5s) and keeps going through transient errors until ctx ends.
func (c *Client) FollowJob(ctx context.Context, id string, w io.Writer, interval time.Duration) (Job, error) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	offset, failures := 0, 0
	for {
		j, err := c.GetJobLogFrom(ctx, id, offset)
		switch {
		case err == nil:
			failures = 0
			if j.Log != "" {
				if _, err := io.WriteString(w, j.Log); err != nil {
					return j, err
				}
				offset += len(j.Log)
			}
			if j.Done() {
				return j, nil
			}
		case IsStatus(err, http.StatusUnauthorized), IsStatus(err, http.StatusForbidden),
			IsStatus(err, http.StatusNotFound), ctx.Err() != nil:
			return j, err
		default: // a blip (network, gateway restart): a 45-minute up should not die of it
			if failures++; failures >= 10 {
				return j, fmt.Errorf("following job %s: %w", id, err)
			}
		}
		select {
		case <-ctx.Done():
			return j, ctx.Err()
		case <-time.After(interval):
		}
	}
}
