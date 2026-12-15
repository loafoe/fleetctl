// Package clienttest has test doubles for pkg/client and its callers.
package clienttest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/require"
)

// Issuer is an OIDC issuer with discovery, JWKS, the device authorization endpoint, an
// authorization endpoint that approves at once, and a token endpoint for the device_code,
// authorization_code (PKCE S256 required) and refresh_token grants. Refresh tokens rotate
// on use, as dex's do.
type Issuer struct {
	*httptest.Server
	t   *testing.T
	key *rsa.PrivateKey

	mu sync.Mutex
	// Pending device polls are answered authorization_pending before the login succeeds
	Pending  int
	TokenTTL time.Duration // ID token lifetime
	// Refresh is the one valid refresh token; Refreshes counts its uses
	Refresh   string
	Refreshes int
	// Connector, when set, goes into every ID token as dex's federated_claims.connector_id
	Connector string
	// Scopes is what the last device or authorization request asked for
	Scopes string
	// Claims are added to (or replace claims of) every ID token the token endpoint issues
	Claims map[string]any
	// AuthRequests are the authorization requests, by the code each was answered with
	AuthRequests map[string]url.Values
	// Logouts are the RP-initiated logout requests (/logout), as dex's end_session_endpoint
	Logouts []LogoutRequest
	// peers are the audiences an authorization asked for with dex's cross-client scope
	// (audience:server:client_id:<peer>); its ID tokens, refreshed ones too, carry them
	peers []string
}

// LogoutRequest is one call of the end_session_endpoint.
type LogoutRequest struct {
	Method string
	Form   url.Values
}

// NewIssuer starts an issuer that stops with the test.
func NewIssuer(t *testing.T) *Issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	f := &Issuer{t: t, key: key, Pending: 1, TokenTTL: time.Hour, AuthRequests: map[string]url.Values{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]any{
			"issuer": f.URL, "jwks_uri": f.URL + "/keys",
			"authorization_endpoint": f.URL + "/auth", "token_endpoint": f.URL + "/token",
			"device_authorization_endpoint":         f.URL + "/device/code",
			"end_session_endpoint":                  f.URL + "/logout",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &key.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"},
		}})
	})
	mux.HandleFunc("POST /device/code", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.Scopes = r.Form.Get("scope")
		f.mu.Unlock()
		WriteJSON(w, http.StatusOK, map[string]any{
			"device_code": "dev-code", "user_code": "ABCD-EFGH", "interval": 1, "expires_in": 300,
			"verification_uri": f.URL + "/device", "verification_uri_complete": f.URL + "/device?user_code=ABCD-EFGH",
		})
	})
	// The authorization endpoint approves straight away: back to redirect_uri with a code
	mux.HandleFunc("GET /auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("response_type") != "code" || q.Get("redirect_uri") == "" || q.Get("code_challenge_method") != "S256" {
			http.Error(w, "unsupported authorization request", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		code := "code-" + strconv.Itoa(len(f.AuthRequests)+1)
		f.AuthRequests[code] = q
		f.Scopes = q.Get("scope")
		f.mu.Unlock()
		back, _ := url.Parse(q.Get("redirect_uri"))
		bq := back.Query()
		bq.Set("code", code)
		bq.Set("state", q.Get("state"))
		back.RawQuery = bq.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		claims := map[string]any{}
		for k, v := range f.Claims {
			claims[k] = v
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			req, ok := f.AuthRequests[r.Form.Get("code")]
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if !ok || req.Get("redirect_uri") != r.Form.Get("redirect_uri") ||
				base64.RawURLEncoding.EncodeToString(sum[:]) != req.Get("code_challenge") {
				WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			delete(f.AuthRequests, r.Form.Get("code")) // codes are single-use
			if n := req.Get("nonce"); n != "" {
				claims["nonce"] = n
			}
			f.peers = nil
			for _, sc := range strings.Fields(req.Get("scope")) {
				if peer, ok := strings.CutPrefix(sc, "audience:server:client_id:"); ok {
					f.peers = append(f.peers, peer)
				}
			}
		case "urn:ietf:params:oauth:grant-type:device_code":
			if r.Form.Get("device_code") != "dev-code" {
				WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			if f.Pending > 0 {
				f.Pending--
				WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "authorization_pending"})
				return
			}
		case "refresh_token":
			if r.Form.Get("refresh_token") != f.Refresh {
				WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			f.Refreshes++
		default:
			WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
			return
		}
		clientID := r.Form.Get("client_id")
		if clientID == "" { // oauth2 may send it as basic auth instead
			clientID, _, _ = r.BasicAuth()
		}
		if len(f.peers) > 0 { // dex: aud is the peers plus the client, azp the client
			claims["aud"] = append(append([]string{}, f.peers...), clientID)
			claims["azp"] = clientID
		}
		f.Refresh = "refresh-" + time.Now().Format(time.RFC3339Nano)
		WriteJSON(w, http.StatusOK, map[string]any{
			"access_token": "access", "token_type": "bearer", "expires_in": int(f.TokenTTL.Seconds()),
			"refresh_token": f.Refresh, "id_token": f.IDToken(clientID, claims),
		})
	})
	// RP-initiated logout: recorded, then back to post_logout_redirect_uri as dex does
	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.Logouts = append(f.Logouts, LogoutRequest{Method: r.Method, Form: r.Form})
		f.mu.Unlock()
		if to := r.Form.Get("post_logout_redirect_uri"); to != "" {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// IDToken signs an ID token for audience; overrides replace or add claims.
func (f *Issuer) IDToken(audience string, overrides map[string]any) string {
	claims := map[string]any{
		"iss": f.URL, "aud": audience, "sub": "user-1", "email": "alice@example.com",
		"groups": []string{"fleetcom-admins"},
		"iat":    time.Now().Unix(), "exp": time.Now().Add(f.TokenTTL).Unix(),
	}
	if f.Connector != "" {
		claims["federated_claims"] = map[string]any{"connector_id": f.Connector, "user_id": "42"}
	}
	for k, v := range overrides {
		claims[k] = v
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: f.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test"))
	require.NoError(f.t, err)
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	require.NoError(f.t, err)
	return raw
}

// WriteJSON writes v as a JSON response.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
