package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// ZoneUse is a hosted zone in a cluster account and whether a new cluster could use it.
type ZoneUse struct {
	Name        string   `json:"name"`
	ID          string   `json:"id"`
	Private     bool     `json:"private"`
	Records     int64    `json:"records"`
	NameServers []string `json:"nameServers,omitempty"`
	Delegated   bool     `json:"delegated"`
	Delegation  string   `json:"delegation,omitempty"`
	UsedBy      string   `json:"usedBy,omitempty"`  // the cluster whose clusterFqdn it is
	Eligible    bool     `json:"eligible"`          // usable as a new cluster's clusterFqdn
	Reason      string   `json:"reason,omitempty"`  // why not
	Account     string   `json:"account,omitempty"` // set by callers listing several accounts
}

// RequestZones queues a zones job for the account; follow it, then read ZonesOutcome.
func (c *Client) RequestZones(ctx context.Context, account string) (Job, error) {
	return c.jobCall(ctx, http.MethodPost, "/v1/accounts/"+url.PathEscape(account)+"/zones", nil)
}

// ZonesOutcome reads a finished zones job.
func ZonesOutcome(j Job) ([]ZoneUse, error) {
	var res struct {
		Zones []ZoneUse `json:"zones"`
	}
	if err := json.Unmarshal(j.Result, &res); err != nil {
		return nil, fmt.Errorf("job %s: no zones result: %w", j.ID, err)
	}
	return res.Zones, nil
}
