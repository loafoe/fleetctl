package client

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// DefaultScopes asks for what the API checks (email for audit records, groups for the
// group gate) plus a refresh token, so a login lasts longer than one ID token.
var DefaultScopes = []string{oidc.ScopeOpenID, "email", "profile", "groups", oidc.ScopeOfflineAccess}

// ErrLoginRequired means there is no usable token and no way to refresh one.
var ErrLoginRequired = errors.New("not logged in, or the login expired: run fleetctl login")

// Credentials are a login's tokens. The API verifies the ID token (its "aud" is the
// client ID), so that is the bearer token; the refresh token renews it.
type Credentials struct {
	Issuer       string    `json:"issuer"`
	ClientID     string    `json:"clientId"`
	Scopes       []string  `json:"scopes"`
	IDToken      string    `json:"idToken"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	Expiry       time.Time `json:"expiry"` // of the ID token
}

// expiryMargin renews a token this long before it expires, so it doesn't lapse in flight.
const expiryMargin = time.Minute

// DeviceLogin runs the OAuth 2.0 device authorization grant (RFC 8628) against the
// issuer: prompt shows the user where to approve, then it polls until they have.
func DeviceLogin(ctx context.Context, lc LoginConfig, scopes []string, prompt func(*oauth2.DeviceAuthResponse)) (Credentials, error) {
	if len(scopes) == 0 {
		scopes = DefaultScopes
	}
	scopes = withScopes(scopes, lc.Scopes)
	provider, err := oidc.NewProvider(ctx, lc.Issuer)
	if err != nil {
		return Credentials{}, fmt.Errorf("OIDC discovery for %s: %w", lc.Issuer, err)
	}
	if provider.Endpoint().DeviceAuthURL == "" {
		return Credentials{}, fmt.Errorf("%s does not support the device authorization grant", lc.Issuer)
	}
	cfg := oauth2.Config{ClientID: lc.ClientID, Endpoint: provider.Endpoint(), Scopes: scopes}
	da, err := cfg.DeviceAuth(ctx)
	if err != nil {
		return Credentials{}, fmt.Errorf("starting device login: %w", err)
	}
	prompt(da)
	tok, err := cfg.DeviceAccessToken(ctx, da)
	if err != nil {
		return Credentials{}, fmt.Errorf("device login: %w", err)
	}
	creds := Credentials{Issuer: lc.Issuer, ClientID: lc.ClientID, Scopes: scopes}
	if err := creds.update(ctx, provider, tok); err != nil {
		return Credentials{}, err
	}
	return creds, nil
}

// withScopes adds the server's required scopes to the client's, once each.
func withScopes(scopes, required []string) []string {
	out := slices.Clone(scopes)
	for _, s := range required {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// update takes the tokens from a token response, verifying the ID token first.
func (c *Credentials) update(ctx context.Context, provider *oidc.Provider, tok *oauth2.Token) error {
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return fmt.Errorf("the issuer returned no ID token (is %q among the scopes?)", oidc.ScopeOpenID)
	}
	idt, err := provider.Verifier(&oidc.Config{ClientID: c.ClientID}).Verify(ctx, raw)
	if err != nil {
		return fmt.Errorf("verifying the ID token: %w", err)
	}
	c.IDToken, c.Expiry = raw, idt.Expiry
	if tok.RefreshToken != "" { // issuers may rotate it; keep the old one if they don't
		c.RefreshToken = tok.RefreshToken
	}
	return nil
}

// Valid reports whether the ID token is usable for at least expiryMargin more.
func (c *Credentials) Valid() bool {
	return c.IDToken != "" && time.Until(c.Expiry) > expiryMargin
}

// Fresh returns a usable ID token, renewing it with the refresh token when it has
// expired. renewed tells the caller to persist c: issuers such as dex rotate refresh
// tokens, so the old one stops working once used.
func (c *Credentials) Fresh(ctx context.Context) (token string, renewed bool, err error) {
	if c.Valid() {
		return c.IDToken, false, nil
	}
	if c.RefreshToken == "" {
		return "", false, ErrLoginRequired
	}
	provider, err := oidc.NewProvider(ctx, c.Issuer)
	if err != nil {
		return "", false, fmt.Errorf("OIDC discovery for %s: %w", c.Issuer, err)
	}
	cfg := oauth2.Config{ClientID: c.ClientID, Endpoint: provider.Endpoint(), Scopes: c.Scopes}
	// An already-expired access token makes the token source refresh straight away
	tok, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: c.RefreshToken, Expiry: time.Unix(1, 0)}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) { // refresh token revoked or expired
			return "", false, fmt.Errorf("%w (%s)", ErrLoginRequired, re.ErrorCode)
		}
		return "", false, fmt.Errorf("renewing the token: %w", err)
	}
	if err := c.update(ctx, provider, tok); err != nil {
		return "", false, err
	}
	return c.IDToken, true, nil
}

// Claims decodes a JWT's payload without verifying it, for display (fleetctl whoami).
func Claims(token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decoding JWT payload: %w", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("decoding JWT payload: %w", err)
	}
	return claims, nil
}
