package github

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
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
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var (
	keyOnce sync.Once
	key     *rsa.PrivateKey
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		key = k
	})
	return key
}

func TestParsePrivateKey(t *testing.T) {
	k := testKey(t)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string][]byte{
		// GitHub hands out PKCS#1; openssl 3 converts to PKCS#8 by default.
		"pkcs1":                 pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}),
		"pkcs8":                 pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}),
		"crlf and leading text": []byte("key for bvf-lab\r\n" + strings.ReplaceAll(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})), "\n", "\r\n")),
	} {
		got, err := ParsePrivateKey(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !got.Equal(k) {
			t.Fatalf("%s: different key", name)
		}
	}
}

func TestParsePrivateKeyRejects(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	k := testKey(t)
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string][]byte{
		"empty":      nil,
		"not pem":    []byte("hello"),
		"ec pkcs8":   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER}),
		"public key": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}),
		"bad der":    pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("secretsecret")}),
		"encrypted": pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("x"),
			Headers: map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-128-CBC,00"}}),
	} {
		_, err := ParsePrivateKey(p)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.Contains(err.Error(), "secretsecret") {
			t.Errorf("%s: key material in error %q", name, err)
		}
	}
}

// verifyJWT checks the RS256 signature and returns header and claims.
func verifyJWT(t *testing.T, pub *rsa.PublicKey, tok string) (hdr, claims map[string]any) {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt has %d parts", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig); err != nil {
		t.Fatalf("jwt signature: %v", err)
	}
	decode := func(s string) map[string]any {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	return decode(parts[0]), decode(parts[1])
}

func TestJWT(t *testing.T) {
	k := testKey(t)
	for _, iss := range []string{"123456", "Iv23liABCDEF"} {
		a := &AppAuth{Issuer: iss, Key: k}
		tok, err := a.jwt(t0)
		if err != nil {
			t.Fatal(err)
		}
		hdr, claims := verifyJWT(t, &k.PublicKey, tok)
		if !reflect.DeepEqual(hdr, map[string]any{"alg": "RS256", "typ": "JWT"}) {
			t.Fatalf("header = %v", hdr)
		}
		// iss stays a JSON string even when it is a numeric app ID.
		if claims["iss"] != iss {
			t.Fatalf("iss = %#v", claims["iss"])
		}
		iat, exp := int64(claims["iat"].(float64)), int64(claims["exp"].(float64))
		if iat != t0.Unix()-60 {
			t.Fatalf("iat = %d, want now-60", iat)
		}
		if exp <= t0.Unix() || exp > t0.Unix()+600 || exp-iat > 600 {
			t.Fatalf("exp = now%+d, iat = now%+d", exp-t0.Unix(), iat-t0.Unix())
		}
		if len(claims) != 3 {
			t.Fatalf("claims = %v", claims)
		}
	}
}

func TestJWTNeedsIssuerAndKey(t *testing.T) {
	if _, err := (&AppAuth{Key: testKey(t)}).jwt(t0); err == nil {
		t.Error("no error without Issuer")
	}
	if _, err := (&AppAuth{Issuer: "1"}).jwt(t0); err == nil {
		t.Error("no error without Key")
	}
}

// fakeApp serves the two endpoints AppAuth uses.
type fakeApp struct {
	t        *testing.T
	key      *rsa.PublicKey
	now      func() time.Time
	lookups  atomic.Int32
	issued   atomic.Int32
	lifetime time.Duration
	bodies   []map[string]any
	mu       sync.Mutex
}

func (f *fakeApp) checkJWT(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		f.t.Errorf("Authorization = %q", auth)
		return false
	}
	_, claims := verifyJWT(f.t, f.key, tok)
	if claims["iss"] != "Iv1.test" {
		f.t.Errorf("iss = %v", claims["iss"])
	}
	checkAPIHeaders(f.t, r, "")
	return true
}

func (f *fakeApp) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/installation", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkJWT(r) {
			return
		}
		f.lookups.Add(1)
		fmt.Fprint(w, `{"id":42,"app_id":1,"account":{"login":"o"}}`)
	})
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkJWT(r) {
			return
		}
		if r.PathValue("id") != "42" {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"message":"Not Found"}`)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("token request body: %v", err)
		}
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.mu.Unlock()
		n := f.issued.Add(1)
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"token":"ghs_%d","expires_at":%q,"permissions":{"checks":"write"}}`,
			n, f.now().Add(f.lifetime).UTC().Format(time.RFC3339))
	})
	return mux
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newFakeApp(t *testing.T, clock *fakeClock) (*fakeApp, *AppAuth) {
	k := testKey(t)
	f := &fakeApp{t: t, key: &k.PublicKey, now: clock.Now, lifetime: time.Hour}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	a := &AppAuth{
		Issuer:    "Iv1.test",
		Key:       k,
		Owner:     "o",
		Repo:      "r",
		BaseURL:   srv.URL,
		UserAgent: "bvflab-test",
		HTTP:      srv.Client(),
		Now:       clock.Now,
	}
	return f, a
}

func TestAppAuthTokenCachedAndRefreshed(t *testing.T) {
	clock := &fakeClock{t: t0}
	f, a := newFakeApp(t, clock)
	ctx := context.Background()

	tok, err := a.Token(ctx)
	if err != nil || tok != "ghs_1" {
		t.Fatalf("Token = %q, %v", tok, err)
	}
	if f.lookups.Load() != 1 {
		t.Fatalf("%d installation lookups", f.lookups.Load())
	}
	// The token is scoped to the one repository.
	if got := f.bodies[0]["repositories"]; !reflect.DeepEqual(got, []any{"r"}) {
		t.Fatalf("token request body = %v", f.bodies[0])
	}

	clock.Advance(54 * time.Minute) // 6 minutes left
	if tok, _ := a.Token(ctx); tok != "ghs_1" || f.issued.Load() != 1 {
		t.Fatalf("Token = %q after %d issued, want cached ghs_1", tok, f.issued.Load())
	}
	clock.Advance(2 * time.Minute) // 4 minutes left
	if tok, _ := a.Token(ctx); tok != "ghs_2" {
		t.Fatalf("Token = %q, want refreshed ghs_2", tok)
	}
	if f.lookups.Load() != 1 {
		t.Fatalf("installation looked up %d times, want once", f.lookups.Load())
	}

	a.Invalidate()
	if tok, _ := a.Token(ctx); tok != "ghs_3" {
		t.Fatalf("Token = %q after Invalidate, want ghs_3", tok)
	}
}

func TestAppAuthGivenInstallation(t *testing.T) {
	clock := &fakeClock{t: t0}
	f, a := newFakeApp(t, clock)
	a.InstallationID = 42
	a.Owner, a.Repo = "", ""
	tok, err := a.Token(context.Background())
	if err != nil || tok != "ghs_1" {
		t.Fatalf("Token = %q, %v", tok, err)
	}
	if f.lookups.Load() != 0 {
		t.Fatal("looked up a given installation")
	}
	if _, ok := f.bodies[0]["repositories"]; ok {
		t.Fatalf("body = %v", f.bodies[0])
	}
}

func TestAppAuthPermissions(t *testing.T) {
	clock := &fakeClock{t: t0}
	f, a := newFakeApp(t, clock)
	a.Permissions = map[string]string{"checks": "write", "actions": "read"}
	if _, err := a.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"checks": "write", "actions": "read"}
	if got := f.bodies[0]["permissions"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("permissions = %v", got)
	}
}

func TestAppAuthConcurrent(t *testing.T) {
	clock := &fakeClock{t: t0}
	f, a := newFakeApp(t, clock)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tok, err := a.Token(context.Background()); err != nil || tok != "ghs_1" {
				t.Errorf("Token = %q, %v", tok, err)
			}
		}()
	}
	wg.Wait()
	if f.issued.Load() != 1 {
		t.Fatalf("%d tokens issued", f.issued.Load())
	}
}

func TestAppAuthErrors(t *testing.T) {
	clock := &fakeClock{t: t0}
	_, a := newFakeApp(t, clock)
	a.InstallationID = 7 // unknown to the fake
	_, err := a.Token(context.Background())
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != 404 {
		t.Fatalf("err = %v", err)
	}

	a = &AppAuth{Issuer: "1", Key: testKey(t)}
	if _, err := a.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "installation") {
		t.Fatalf("no installation and no repo: err = %v", err)
	}
}

func TestAppAuthShortLivedToken(t *testing.T) {
	clock := &fakeClock{t: t0}
	f, a := newFakeApp(t, clock)
	f.lifetime = time.Minute // under the refresh margin
	if _, err := a.Token(context.Background()); err == nil {
		t.Fatal("accepted a token that expires within the refresh margin")
	}
}

// TestAppAuthWithClient uses an AppAuth as a Client's token source.
func TestAppAuthWithClient(t *testing.T) {
	clock := &fakeClock{t: t0}
	k := testKey(t)
	f := &fakeApp{t: t, key: &k.PublicKey, now: clock.Now, lifetime: time.Hour}
	mux := http.NewServeMux()
	mux.Handle("/app/", f.handler())
	mux.Handle("/repos/o/r/installation", f.handler())
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
		checkAPIHeaders(t, r, "ghs_1")
		fmt.Fprint(w, `{"id":1}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	a := &AppAuth{Issuer: "Iv1.test", Key: k, Owner: "o", Repo: "r", BaseURL: srv.URL, UserAgent: "bvflab-test", Now: clock.Now}
	c := &Client{BaseURL: srv.URL, Owner: "o", Repo: "r", UserAgent: "bvflab-test", Auth: a}
	if _, err := c.GetRun(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
}
