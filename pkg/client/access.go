package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Subject kinds of a binding.
const (
	KindGroup = "group"
	KindUser  = "user"
)

// App is an application people log in to with single sign-on.
type App struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	URL          string   `json:"url"`
	Roles        []string `json:"roles"` // lowest first
	Claim        string   `json:"claim"`
	RedirectURIs []string `json:"redirectUris"`
	Public       bool     `json:"public"`
	ClientID     string   `json:"clientId"`
	CreatedBy    string   `json:"createdBy"`
	// Counts, set in lists
	Bindings int `json:"bindings,omitempty"`
	Defaults int `json:"defaults,omitempty"`
	Users    int `json:"users,omitempty"`
}

// AppType is a kind of application the server knows.
type AppType struct {
	Name   string   `json:"name"`
	Title  string   `json:"title"`
	Roles  []string `json:"roles,omitempty"` // empty: each app names its own
	Public bool     `json:"public,omitempty"`
}

// AppList is GET /v1/apps.
type AppList struct {
	Apps  []App     `json:"apps"`
	Types []AppType `json:"types"`
}

// Binding gives a group or user a role.
type Binding struct {
	Kind      string `json:"kind"`
	SubjectID string `json:"subjectId"`
	Display   string `json:"display"`
	Role      string `json:"role"`
	Default   bool   `json:"default,omitempty"` // inherited from the type's defaults
	Scope     string `json:"scope,omitempty"`   // group views: the app, or default:<type>
}

// Via is one binding that grants access.
type Via struct {
	Kind    string `json:"kind"`
	Display string `json:"display"`
	Role    string `json:"role"`
	Default bool   `json:"default,omitempty"`
}

// User is a person in the identity provider.
type User struct {
	ID        string   `json:"id"`
	LoginName string   `json:"loginName"`
	Name      string   `json:"name,omitempty"`
	Email     string   `json:"email,omitempty"`
	Active    bool     `json:"active"`
	Groups    []string `json:"groups,omitempty"` // set in searches
}

// UserList is a page of a user search.
type UserList struct {
	Users []User `json:"users"`
	Total int    `json:"total"`
}

// UserAccess is every app one user can log in to.
type UserAccess struct {
	User   User     `json:"user"`
	Groups []string `json:"groups"`
	Apps   []struct {
		App  string `json:"app"`
		Type string `json:"type"`
		URL  string `json:"url"`
		Role string `json:"role"`
		Via  []Via  `json:"via"`
	} `json:"apps"`
}

// Group is a set of users that can be given access together.
type Group struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Members     int       `json:"members,omitempty"`
	Bindings    []Binding `json:"bindings,omitempty"`
}

// GroupDetail is a group with its members and the access it has.
type GroupDetail struct {
	Group    Group     `json:"group"`
	Members  []User    `json:"members"`
	Bindings []Binding `json:"bindings"`
}

// Snippet is settings to put into an application.
type Snippet struct {
	Title    string `json:"title"`
	Language string `json:"language"`
	Text     string `json:"text"`
}

// AppDetail is an app, its bindings, who that lets in, and its settings.
type AppDetail struct {
	App      App       `json:"app"`
	Issuer   string    `json:"issuer"`
	Bindings []Binding `json:"bindings"`
	Access   []struct {
		User User   `json:"user"`
		Role string `json:"role"`
		Via  []Via  `json:"via"`
	} `json:"access"`
	Snippets []Snippet `json:"snippets"`
}

// AppSecret is the reply to a registration, change or secret rotation. ClientSecret is shown
// this once.
type AppSecret struct {
	App          App       `json:"app"`
	ClientSecret string    `json:"clientSecret,omitempty"`
	Snippets     []Snippet `json:"snippets"`
}

// AppRequest registers or changes an app; on a change, empty fields stay as they are.
type AppRequest struct {
	Type         string   `json:"type,omitempty"`
	URL          string   `json:"url,omitempty"`
	Roles        []string `json:"roles,omitempty"`
	Claim        string   `json:"claim,omitempty"`
	RedirectURIs []string `json:"redirectUris,omitempty"`
	Public       bool     `json:"public,omitempty"`
}

// Target is what a binding is set on: one app, or the defaults of a type.
type Target struct {
	App  string
	Type string // with App empty
}

func (t Target) path() string {
	if t.App != "" {
		return "/v1/apps/" + url.PathEscape(t.App)
	}
	return "/v1/app-defaults/" + url.PathEscape(t.Type)
}

// Wanted is one binding of a replacement set.
type Wanted struct {
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Role    string `json:"role"`
}

// Change is one difference a replacement makes; an empty From adds, an empty To removes.
type Change struct {
	Kind    string `json:"kind"`
	Display string `json:"display"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

func (c *Client) send(ctx context.Context, method, path string, in, out any) error {
	if in == nil {
		return c.do(ctx, method, path, nil, out)
	}
	body, err := jsonBody(in)
	if err != nil {
		return err
	}
	return c.do(ctx, method, path, body, out)
}

// SearchUsers finds people by part of a name, login name or email; "" lists them.
func (c *Client) SearchUsers(ctx context.Context, query string, limit int) (UserList, error) {
	var out UserList
	q := url.Values{"query": {query}, "limit": {strconv.Itoa(limit)}}
	err := c.send(ctx, http.MethodGet, "/v1/users?"+q.Encode(), nil, &out)
	return out, err
}

// UserAccess shows one user (ID, login name or email) and what they can log in to.
func (c *Client) UserAccess(ctx context.Context, user string) (UserAccess, error) {
	var out UserAccess
	err := c.send(ctx, http.MethodGet, "/v1/users/"+url.PathEscape(user), nil, &out)
	return out, err
}

// ListGroups lists the groups.
func (c *Client) ListGroups(ctx context.Context) ([]Group, error) {
	var out struct {
		Groups []Group `json:"groups"`
	}
	err := c.send(ctx, http.MethodGet, "/v1/groups", nil, &out)
	return out.Groups, err
}

// GetGroup shows a group's members and access.
func (c *Client) GetGroup(ctx context.Context, name string) (GroupDetail, error) {
	var out GroupDetail
	err := c.send(ctx, http.MethodGet, "/v1/groups/"+url.PathEscape(name), nil, &out)
	return out, err
}

// CreateGroup adds an empty group.
func (c *Client) CreateGroup(ctx context.Context, name, description string) error {
	return c.send(ctx, http.MethodPut, "/v1/groups/"+url.PathEscape(name), map[string]string{"description": description}, nil)
}

// DeleteGroup removes a group that has no access.
func (c *Client) DeleteGroup(ctx context.Context, name string) error {
	return c.send(ctx, http.MethodDelete, "/v1/groups/"+url.PathEscape(name), nil, nil)
}

// AddMembers puts users (IDs, login names or emails) in a group: all of them or, when one
// is unknown, none.
func (c *Client) AddMembers(ctx context.Context, group string, users []string) ([]User, error) {
	var out struct {
		Added []User `json:"added"`
	}
	err := c.send(ctx, http.MethodPost, "/v1/groups/"+url.PathEscape(group)+"/members", map[string]any{"users": users}, &out)
	return out.Added, err
}

// RemoveMember takes a user out of a group.
func (c *Client) RemoveMember(ctx context.Context, group, user string) error {
	return c.send(ctx, http.MethodDelete, "/v1/groups/"+url.PathEscape(group)+"/members/"+url.PathEscape(user), nil, nil)
}

// ListApps lists the apps and the types the server knows.
func (c *Client) ListApps(ctx context.Context) (AppList, error) {
	var out AppList
	err := c.send(ctx, http.MethodGet, "/v1/apps", nil, &out)
	return out, err
}

// GetApp shows one app.
func (c *Client) GetApp(ctx context.Context, name string) (AppDetail, error) {
	var out AppDetail
	err := c.send(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(name), nil, &out)
	return out, err
}

// PutApp registers an app, or changes an existing one.
func (c *Client) PutApp(ctx context.Context, name string, req AppRequest) (AppSecret, error) {
	var out AppSecret
	err := c.send(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(name), req, &out)
	return out, err
}

// ClusterAccessChange is the outcome of wiring a cluster's Argo CD to application access.
type ClusterAccessChange struct {
	App     *App   `json:"app,omitempty" yaml:"app,omitempty"`
	Job     *Job   `json:"job,omitempty" yaml:"job,omitempty"`
	Warning string `json:"warning,omitempty" yaml:"warning,omitempty"`
}

// EnableClusterAccess registers a cluster's Argo CD as an application and queues the up
// that applies it. replace takes over from a login it already has.
func (c *Client) EnableClusterAccess(ctx context.Context, stack string, replace bool) (ClusterAccessChange, error) {
	var out ClusterAccessChange
	err := c.send(ctx, http.MethodPut, "/v1/clusters/"+url.PathEscape(stack)+"/access", map[string]any{"replace": replace}, &out)
	return out, err
}

// DisableClusterAccess removes a cluster's Argo CD from application access.
func (c *Client) DisableClusterAccess(ctx context.Context, stack string) (ClusterAccessChange, error) {
	var out ClusterAccessChange
	err := c.send(ctx, http.MethodDelete, "/v1/clusters/"+url.PathEscape(stack)+"/access", nil, &out)
	return out, err
}

// DeleteApp removes an app, its client and its bindings.
func (c *Client) DeleteApp(ctx context.Context, name string) error {
	return c.send(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(name), nil, nil)
}

// RotateAppSecret replaces an app's client secret.
func (c *Client) RotateAppSecret(ctx context.Context, name string) (AppSecret, error) {
	var out AppSecret
	err := c.send(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(name)+"/secret", nil, &out)
	return out, err
}

// Defaults are the bindings every app of a type has.
func (c *Client) Defaults(ctx context.Context, appType string) ([]Binding, error) {
	var out struct {
		Bindings []Binding `json:"bindings"`
	}
	err := c.send(ctx, http.MethodGet, "/v1/app-defaults/"+url.PathEscape(appType), nil, &out)
	return out.Bindings, err
}

// Grant gives a group or user a role, replacing the role they had there.
func (c *Client) Grant(ctx context.Context, t Target, kind, subject, role string) (Binding, error) {
	var out struct {
		Binding Binding `json:"binding"`
	}
	err := c.send(ctx, http.MethodPut, t.path()+"/bindings/"+url.PathEscape(kind)+"/"+url.PathEscape(subject),
		map[string]string{"role": role}, &out)
	return out.Binding, err
}

// Revoke removes a group's or user's binding.
func (c *Client) Revoke(ctx context.Context, t Target, kind, subject string) (Binding, error) {
	var out struct {
		Binding Binding `json:"binding"`
	}
	err := c.send(ctx, http.MethodDelete, t.path()+"/bindings/"+url.PathEscape(kind)+"/"+url.PathEscape(subject), nil, &out)
	return out.Binding, err
}

// ReplaceBindings sets a target's whole set; with dryRun it only reports the changes.
func (c *Client) ReplaceBindings(ctx context.Context, t Target, wanted []Wanted, dryRun bool) ([]Change, error) {
	if wanted == nil {
		wanted = []Wanted{}
	}
	var out struct {
		Changes []Change `json:"changes"`
	}
	err := c.send(ctx, http.MethodPut, t.path()+"/bindings", map[string]any{"bindings": wanted, "dryRun": dryRun}, &out)
	return out.Changes, err
}
