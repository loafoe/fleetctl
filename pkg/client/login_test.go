package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loafoe/fleetctl/pkg/client/clienttest"
	"golang.org/x/oauth2"
)

func TestDeviceLogin(t *testing.T) {
	iss := clienttest.NewIssuer(t)
	var shown *oauth2.DeviceAuthResponse
	creds, err := DeviceLogin(context.Background(), LoginConfig{Issuer: iss.URL, ClientID: "fleetcom-api"}, nil,
		func(da *oauth2.DeviceAuthResponse) { shown = da })
	require.NoError(t, err)

	require.NotNil(t, shown)
	assert.Equal(t, "ABCD-EFGH", shown.UserCode)
	assert.Equal(t, iss.URL+"/device?user_code=ABCD-EFGH", shown.VerificationURIComplete)
	assert.Zero(t, iss.Pending, "polled through authorization_pending")

	assert.Equal(t, iss.URL, creds.Issuer)
	assert.Equal(t, DefaultScopes, creds.Scopes)
	assert.Equal(t, iss.Refresh, creds.RefreshToken)
	assert.True(t, creds.Valid())
	claims, err := Claims(creds.IDToken)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", claims["email"])
	assert.Equal(t, "fleetcom-api", claims["aud"])
}

func TestDeviceLoginRejectsATokenForAnotherClient(t *testing.T) {
	iss := clienttest.NewIssuer(t)
	iss.Pending = 0
	// The issuer answers for whatever client_id is sent, so ask as one client and verify as another
	creds := Credentials{Issuer: iss.URL, ClientID: "someone-else"}
	err := creds.update(context.Background(), mustProvider(t, iss.URL), tokenWithID(iss.IDToken("fleetcom-api", nil)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "verifying the ID token")
}

func TestFreshKeepsAValidToken(t *testing.T) {
	iss := clienttest.NewIssuer(t)
	creds := Credentials{Issuer: iss.URL, ClientID: "fleetcom-api", IDToken: iss.IDToken("fleetcom-api", nil),
		RefreshToken: "unused", Expiry: time.Now().Add(time.Hour)}
	tok, renewed, err := creds.Fresh(context.Background())
	require.NoError(t, err)
	assert.False(t, renewed)
	assert.Equal(t, creds.IDToken, tok)
	assert.Zero(t, iss.Refreshes)
}

func TestFreshRenewsAndKeepsTheRotatedRefreshToken(t *testing.T) {
	iss := clienttest.NewIssuer(t)
	iss.Refresh = "refresh-0"
	creds := Credentials{Issuer: iss.URL, ClientID: "fleetcom-api", Scopes: DefaultScopes,
		IDToken: "expired", RefreshToken: "refresh-0", Expiry: time.Now().Add(30 * time.Second)} // inside the margin
	tok, renewed, err := creds.Fresh(context.Background())
	require.NoError(t, err)
	assert.True(t, renewed)
	assert.Equal(t, 1, iss.Refreshes)
	assert.Equal(t, creds.IDToken, tok)
	assert.NotEqual(t, "refresh-0", creds.RefreshToken)
	assert.Equal(t, iss.Refresh, creds.RefreshToken, "the rotated refresh token is kept")
	assert.True(t, creds.Valid())

	// The rotated token works for the next renewal; the old one would not
	creds.Expiry = time.Now()
	_, renewed, err = creds.Fresh(context.Background())
	require.NoError(t, err)
	assert.True(t, renewed)
	assert.Equal(t, 2, iss.Refreshes)
}

func TestFreshNeedsLoginWhenRefreshFailsOrIsMissing(t *testing.T) {
	iss := clienttest.NewIssuer(t)
	iss.Refresh = "current"
	revoked := Credentials{Issuer: iss.URL, ClientID: "fleetcom-api", RefreshToken: "revoked", Expiry: time.Now()}
	_, _, err := revoked.Fresh(context.Background())
	assert.True(t, errors.Is(err, ErrLoginRequired), "%v", err)
	assert.Contains(t, err.Error(), "invalid_grant")

	none := Credentials{Issuer: iss.URL, ClientID: "fleetcom-api", IDToken: "x", Expiry: time.Now()}
	_, _, err = none.Fresh(context.Background())
	assert.ErrorIs(t, err, ErrLoginRequired)
}

func TestClaimsRejectsNonJWT(t *testing.T) {
	_, err := Claims("opaque")
	assert.Error(t, err)
}

func mustProvider(t *testing.T, issuer string) *oidc.Provider {
	t.Helper()
	p, err := oidc.NewProvider(context.Background(), issuer)
	require.NoError(t, err)
	return p
}

func tokenWithID(idToken string) *oauth2.Token {
	return (&oauth2.Token{AccessToken: "access"}).WithExtra(map[string]any{"id_token": idToken})
}
