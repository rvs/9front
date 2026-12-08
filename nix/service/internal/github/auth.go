package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ParsePrivateKey parses a GitHub App's RSA private key from PEM, in
// PKCS#1 ("RSA PRIVATE KEY", as GitHub hands it out) or PKCS#8
// ("PRIVATE KEY") form.
func ParsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("github: private key: no PEM block")
	}
	if _, ok := block.Headers["Proc-Type"]; ok {
		return nil, errors.New("github: private key: encrypted PEM is not supported")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("github: private key: %w", err)
		}
		return k, nil
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("github: private key: %w", err)
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("github: private key: %T, want RSA", k)
		}
		return rk, nil
	}
	return nil, fmt.Errorf("github: private key: unexpected PEM type %q", block.Type)
}

const (
	// GitHub rejects app JWTs whose exp is more than 10 minutes ahead.
	// iat is backdated for clock skew, and exp-iat kept within 10
	// minutes too.
	jwtBackdate = 60 * time.Second
	jwtLifetime = 9 * time.Minute

	// RefreshMargin is how long before expiry an installation token is
	// replaced.  Installation tokens live an hour.
	RefreshMargin = 5 * time.Minute

	maxAuthResponse = 1 << 20
)

// AppAuth is a TokenSource that authenticates as a GitHub App
// installation.  It caches the installation token and fetches a new
// one when less than RefreshMargin is left.  It is safe for concurrent
// use.
type AppAuth struct {
	// Issuer is the JWT iss claim: the app's client ID ("Iv23..."),
	// which GitHub recommends, or its numeric app ID.
	Issuer string
	Key    *rsa.PrivateKey
	// InstallationID is the app's installation; 0 means look it up
	// from Owner/Repo.
	InstallationID int64
	// Owner and Repo name the repository.  If Repo is set, tokens are
	// scoped to that one repository.
	Owner, Repo string
	// Permissions, if set, narrows the token's permissions further,
	// e.g. {"checks": "write", "actions": "read"}.
	Permissions map[string]string
	BaseURL     string           // default DefaultBaseURL
	UserAgent   string           // default DefaultUserAgent
	HTTP        *http.Client     // default http.DefaultClient
	Now         func() time.Time // default time.Now

	mu      sync.Mutex
	instID  int64
	token   string
	expires time.Time
}

// Token returns a valid installation token.
func (a *AppAuth) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.token != "" && a.expires.Sub(now) >= RefreshMargin {
		return a.token, nil
	}
	if a.instID == 0 {
		a.instID = a.InstallationID
	}
	if a.instID == 0 {
		id, err := a.lookupInstallation(ctx, now)
		if err != nil {
			return "", err
		}
		a.instID = id
	}
	tok, exp, err := a.newToken(ctx, now)
	if err != nil {
		return "", err
	}
	if exp.Sub(now) < RefreshMargin {
		return "", fmt.Errorf("github: installation token expires at %v, too soon", exp)
	}
	a.token, a.expires = tok, exp
	return tok, nil
}

// Invalidate drops the cached token, e.g. after the API rejected it.
func (a *AppAuth) Invalidate() {
	a.mu.Lock()
	a.token = ""
	a.mu.Unlock()
}

func (a *AppAuth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *AppAuth) base() string {
	if a.BaseURL == "" {
		return DefaultBaseURL
	}
	return strings.TrimRight(a.BaseURL, "/")
}

// jwt returns the app's RS256 JSON Web Token, valid around now.
func (a *AppAuth) jwt(now time.Time) (string, error) {
	if a.Issuer == "" || a.Key == nil {
		return "", errors.New("github: app auth needs Issuer and Key")
	}
	iat := now.Add(-jwtBackdate)
	claims, err := json.Marshal(struct {
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
		Iss string `json:"iss"`
	}{iat.Unix(), iat.Add(jwtLifetime + jwtBackdate).Unix(), a.Issuer})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signed := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	h := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.Key, crypto.SHA256, h[:])
	if err != nil {
		return "", fmt.Errorf("github: sign jwt: %w", err)
	}
	return signed + "." + enc.EncodeToString(sig), nil
}

// appCall makes a request authenticated as the app itself.
func (a *AppAuth) appCall(ctx context.Context, now time.Time, method, path string, in, out any) error {
	jwt, err := a.jwt(now)
	if err != nil {
		return err
	}
	req, err := newRequest(ctx, method, a.base()+path, in, jwt, a.UserAgent)
	if err != nil {
		return err
	}
	hc := a.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("github: app auth: %w", err)
	}
	defer resp.Body.Close()
	return decode(resp, out, maxAuthResponse, now)
}

func (a *AppAuth) lookupInstallation(ctx context.Context, now time.Time) (int64, error) {
	if a.Owner == "" || a.Repo == "" {
		return 0, errors.New("github: app auth needs InstallationID or Owner and Repo to look up the installation")
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	path := "/repos/" + url.PathEscape(a.Owner) + "/" + url.PathEscape(a.Repo) + "/installation"
	if err := a.appCall(ctx, now, "GET", path, nil, &inst); err != nil {
		return 0, fmt.Errorf("github: find installation: %w", err)
	}
	if inst.ID == 0 {
		return 0, errors.New("github: find installation: no id in response")
	}
	return inst.ID, nil
}

func (a *AppAuth) newToken(ctx context.Context, now time.Time) (string, time.Time, error) {
	var req struct {
		Repositories []string          `json:"repositories,omitempty"`
		Permissions  map[string]string `json:"permissions,omitempty"`
	}
	if a.Repo != "" {
		req.Repositories = []string{a.Repo}
	}
	req.Permissions = a.Permissions
	var resp struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	path := "/app/installations/" + strconv.FormatInt(a.instID, 10) + "/access_tokens"
	if err := a.appCall(ctx, now, "POST", path, &req, &resp); err != nil {
		return "", time.Time{}, fmt.Errorf("github: installation token: %w", err)
	}
	if resp.Token == "" {
		return "", time.Time{}, errors.New("github: installation token: empty token in response")
	}
	return resp.Token, resp.ExpiresAt, nil
}
