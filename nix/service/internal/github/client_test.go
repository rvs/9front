package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "ghs_secret_installation_token"

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// checkAPIHeaders fails the test unless r carries the headers every
// API request must have.
func checkAPIHeaders(t *testing.T, r *http.Request, auth string) {
	t.Helper()
	if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
		t.Errorf("%s %s: Accept = %q", r.Method, r.URL.Path, got)
	}
	if got := r.Header.Get("X-GitHub-Api-Version"); got != "2022-11-28" {
		t.Errorf("%s %s: X-GitHub-Api-Version = %q", r.Method, r.URL.Path, got)
	}
	if got := r.Header.Get("User-Agent"); got != "bvflab-test" {
		t.Errorf("%s %s: User-Agent = %q", r.Method, r.URL.Path, got)
	}
	if auth != "" {
		if got := r.Header.Get("Authorization"); got != "Bearer "+auth {
			t.Errorf("%s %s: Authorization = %q", r.Method, r.URL.Path, got)
		}
	}
}

// newTestClient serves mux on an httptest server and returns a client
// for repository o/r on it.  Every request is checked for the API
// headers.
func newTestClient(t *testing.T, mux http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAPIHeaders(t, r, testToken)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c := &Client{
		BaseURL:   srv.URL,
		Owner:     "o",
		Repo:      "r",
		UserAgent: "bvflab-test",
		HTTP:      srv.Client(),
		Auth:      StaticToken(testToken),
		Now:       func() time.Time { return t0 },
	}
	return c, srv
}

func TestRequestHeaders(t *testing.T) {
	mux := http.NewServeMux()
	var n atomic.Int32
	mux.HandleFunc("GET /repos/o/r/actions/runs/7", func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		fmt.Fprint(w, `{"id":7}`)
	})
	c, _ := newTestClient(t, mux)
	if _, err := c.GetRun(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 1 {
		t.Fatalf("handler called %d times", n.Load())
	}
}

func TestDefaultUserAgent(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		fmt.Fprint(w, `{"id":7}`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Owner: "o", Repo: "r", Auth: StaticToken("x")}
	if _, err := c.GetRun(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if ua != "bvflab" {
		t.Fatalf("User-Agent = %q", ua)
	}
}

func TestTokenErrorAbortsRequest(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.Add(1) }))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Owner: "o", Repo: "r", Auth: failingToken{}}
	_, err := c.GetRun(context.Background(), 7)
	if err == nil || !strings.Contains(err.Error(), "no token today") {
		t.Fatalf("err = %v", err)
	}
	if n.Load() != 0 {
		t.Fatal("request sent without a token")
	}
}

type failingToken struct{}

func (failingToken) Token(context.Context) (string, error) { return "", errors.New("no token today") }

func TestAPIError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		fmt.Fprint(w, `{"message":"Not Found","documentation_url":"https://docs.github.com/rest","status":"404"}`)
	})
	mux.HandleFunc("POST /repos/o/r/check-runs", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(422)
		fmt.Fprint(w, `{"message":"Validation Failed","errors":[{"resource":"CheckRun","field":"head_sha","code":"invalid"},{"message":"No commit found for SHA"}]}`)
	})
	mux.HandleFunc("GET /repos/o/r/actions/runs/2", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		fmt.Fprint(w, "<html>"+strings.Repeat("bad gateway ", 1000)+"</html>")
	})
	c, _ := newTestClient(t, mux)
	ctx := context.Background()

	_, err := c.GetRun(ctx, 1)
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v (%T), want *APIError", err, err)
	}
	if ae.StatusCode != 404 || ae.Message != "Not Found" || ae.DocumentationURL != "https://docs.github.com/rest" || ae.RateLimited {
		t.Fatalf("APIError = %+v", ae)
	}
	if ae.Method != "GET" || ae.Path != "/repos/o/r/actions/runs/1" {
		t.Fatalf("APIError = %+v", ae)
	}
	if s := err.Error(); !strings.Contains(s, "404") || !strings.Contains(s, "Not Found") || !strings.Contains(s, "/repos/o/r/actions/runs/1") {
		t.Fatalf("Error() = %q", s)
	}

	_, err = c.CreateCheckRun(ctx, CheckRun{Name: "n", HeadSHA: "abc"})
	if !errors.As(err, &ae) || ae.StatusCode != 422 {
		t.Fatalf("err = %v", err)
	}
	for _, s := range []string{"Validation Failed", "head_sha", "invalid", "No commit found for SHA"} {
		if !strings.Contains(ae.Message, s) {
			t.Errorf("Message %q lacks %q", ae.Message, s)
		}
	}

	_, err = c.GetRun(ctx, 2)
	if !errors.As(err, &ae) || ae.StatusCode != 502 {
		t.Fatalf("err = %v", err)
	}
	if !strings.HasPrefix(ae.Message, "<html>bad gateway") || len(ae.Message) > 300 {
		t.Fatalf("Message = %q", ae.Message)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Fatal("token in error")
	}
}

func TestRateLimit(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		header  map[string]string
		message string
		limited bool
		wait    time.Duration
	}{
		{"primary", 403, map[string]string{
			"X-RateLimit-Remaining": "0",
			"X-RateLimit-Reset":     strconv.FormatInt(t0.Add(125*time.Second).Unix(), 10),
		}, "API rate limit exceeded for installation ID 1.", true, 125 * time.Second},
		{"primary 429", 429, map[string]string{
			"X-RateLimit-Remaining": "0",
			"X-RateLimit-Reset":     strconv.FormatInt(t0.Add(time.Hour).Unix(), 10),
		}, "API rate limit exceeded", true, time.Hour},
		{"retry-after", 429, map[string]string{"Retry-After": "30"}, "slow down", true, 30 * time.Second},
		{"retry-after wins", 403, map[string]string{
			"Retry-After":           "7",
			"X-RateLimit-Remaining": "0",
			"X-RateLimit-Reset":     strconv.FormatInt(t0.Add(time.Hour).Unix(), 10),
		}, "", true, 7 * time.Second},
		{"secondary without headers", 403, nil, "You have exceeded a secondary rate limit. Please wait a few minutes before you try again.", true, time.Minute},
		{"reset in the past", 403, map[string]string{
			"X-RateLimit-Remaining": "0",
			"X-RateLimit-Reset":     strconv.FormatInt(t0.Add(-time.Minute).Unix(), 10),
		}, "", true, 0},
		{"forbidden", 403, map[string]string{"X-RateLimit-Remaining": "4999"}, "Resource not accessible by integration", false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"message":%q}`, tc.message)
			})
			c, _ := newTestClient(t, mux)
			_, err := c.GetRun(context.Background(), 1)
			var ae *APIError
			if !errors.As(err, &ae) {
				t.Fatalf("err = %v", err)
			}
			if ae.RateLimited != tc.limited || ae.RetryAfter != tc.wait {
				t.Fatalf("RateLimited %v RetryAfter %v, want %v %v", ae.RateLimited, ae.RetryAfter, tc.limited, tc.wait)
			}
			d, ok := RetryAfter(err)
			if ok != tc.limited || d != tc.wait {
				t.Fatalf("RetryAfter(err) = %v %v", d, ok)
			}
		})
	}
	if _, ok := RetryAfter(errors.New("other")); ok {
		t.Fatal("RetryAfter of a plain error")
	}
}

// TestPagination follows Link rel="next" until it runs out.
func TestPagination(t *testing.T) {
	mux := http.NewServeMux()
	var srvURL string
	mux.HandleFunc("GET /repos/o/r/actions/runs/9/artifacts", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page == 0 {
			page = 1
		}
		last := fmt.Sprintf(`<%s/repositories/1/actions/runs/9/artifacts?per_page=100&page=3>; rel="last"`, srvURL)
		if page < 3 {
			// GitHub's next links use /repositories/{id}/..., not the path we asked for.
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/actions/runs/9/artifacts?per_page=100&page=%d>; rel="next", %s`, srvURL, page+1, last))
		}
		fmt.Fprintf(w, `{"total_count":3,"artifacts":[{"id":%d,"name":"a%d"}]}`, page, page)
	})
	c, srv := newTestClient(t, mux)
	srvURL = srv.URL
	arts, err := c.ListArtifacts(context.Background(), 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 3 || arts[0].ID != 1 || arts[2].Name != "a3" {
		t.Fatalf("artifacts = %+v", arts)
	}
}

func TestPaginationCap(t *testing.T) {
	mux := http.NewServeMux()
	var srvURL string
	var n atomic.Int32
	mux.HandleFunc("GET /repos/o/r/actions/runs/9/artifacts", func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		// A runaway server: the next page is always the same page.
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/actions/runs/9/artifacts?page=2>; rel="next"`, srvURL))
		fmt.Fprint(w, `{"artifacts":[{"id":1}]}`)
	})
	c, srv := newTestClient(t, mux)
	srvURL = srv.URL
	arts, err := c.ListArtifacts(context.Background(), 9)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != DefaultMaxPages || len(arts) != DefaultMaxPages {
		t.Fatalf("%d requests, %d artifacts", n.Load(), len(arts))
	}
	n.Store(0)
	c.MaxPages = 3
	if _, err := c.ListArtifacts(context.Background(), 9); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 {
		t.Fatalf("%d requests with MaxPages 3", n.Load())
	}
}

// TestPaginationStaysOnHost refuses a next link to another host, which
// would otherwise receive the token.
func TestPaginationStaysOnHost(t *testing.T) {
	var leaked atomic.Value
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(r.Header.Get("Authorization"))
		fmt.Fprint(w, `{"artifacts":[]}`)
	}))
	defer evil.Close()
	evilURL := strings.Replace(evil.URL, "127.0.0.1", "localhost", 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/9/artifacts", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", fmt.Sprintf(`<%s/x?page=2>; rel="next"`, evilURL))
		fmt.Fprint(w, `{"artifacts":[{"id":1}]}`)
	})
	c, _ := newTestClient(t, mux)
	_, err := c.ListArtifacts(context.Background(), 9)
	if err == nil || !strings.Contains(err.Error(), "next page") {
		t.Fatalf("err = %v", err)
	}
	if leaked.Load() != nil {
		t.Fatalf("request sent to foreign host with Authorization %q", leaked.Load())
	}
}

func TestNextLink(t *testing.T) {
	cases := map[string]string{
		``: ``,
		`<https://api.github.com/x?page=2>; rel="next"`:                                            `https://api.github.com/x?page=2`,
		`<https://a/x?page=1>; rel="prev", <https://a/x?page=3>; rel="next"`:                       `https://a/x?page=3`,
		`<https://a/x?page=3>; rel="last", <https://a/x?page=1>; rel="first"`:                      ``,
		`<https://a/x?page=3>;rel=next`:                                                            `https://a/x?page=3`,
		`<https://a/x?a=1,2>; rel="next"`:                                                          `https://a/x?a=1,2`,
		`<https://a/x?page=3>; rel="prev next"`:                                                    `https://a/x?page=3`,
		`garbage`:                                                                                  ``,
		`<https://a/x?page=2>; title="next", <https://a/x?page=9>; rel="last"`:                     ``,
		`<https://a/x?page=2>; rel="next"; title="x", <https://a/x?page=9>; rel="last"; title="y"`: `https://a/x?page=2`,
	}
	for in, want := range cases {
		if got := nextLink(in); got != want {
			t.Errorf("nextLink(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResponseSizeLimit(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id":1,"name":%q}`, strings.Repeat("x", 2000))
	})
	c, _ := newTestClient(t, mux)
	c.MaxResponseBytes = 1000
	_, err := c.GetRun(context.Background(), 1)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v", err)
	}
	c.MaxResponseBytes = 0 // default 10 MB
	if _, err := c.GetRun(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
}

func TestBadJSON(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":`)
	})
	c, _ := newTestClient(t, mux)
	if _, err := c.GetRun(context.Background(), 1); err == nil {
		t.Fatal("no error for truncated JSON")
	}
}

// TestUnauthorizedInvalidatesToken drops a cached token the server
// rejected, so the next call fetches a fresh one.
func TestUnauthorizedInvalidatesToken(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"message":"Bad credentials"}`)
	})
	c, _ := newTestClient(t, mux)
	ts := &invalidatingToken{}
	c.Auth = ts
	_, err := c.GetRun(context.Background(), 1)
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != 401 {
		t.Fatalf("err = %v", err)
	}
	if ts.invalidated.Load() != 1 {
		t.Fatalf("Invalidate called %d times", ts.invalidated.Load())
	}
}

type invalidatingToken struct{ invalidated atomic.Int32 }

func (*invalidatingToken) Token(context.Context) (string, error) { return testToken, nil }
func (t *invalidatingToken) Invalidate()                         { t.invalidated.Add(1) }

// TestGoStripsAuthOnCrossHostRedirect documents the net/http behaviour
// the JSON calls rely on: Authorization survives a redirect to the same
// host but not to another one.  127.0.0.1 and localhost are different
// hosts to net/http even though they are the same machine.
func TestGoStripsAuthOnCrossHostRedirect(t *testing.T) {
	var got atomic.Value
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
	}))
	defer target.Close()
	other := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)
	if other == target.URL {
		t.Skip("httptest server not on 127.0.0.1")
	}
	for _, tc := range []struct {
		to   string
		want string
	}{
		{target.URL, "Bearer x"},
		{other, ""},
	} {
		src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, tc.to+"/blob", http.StatusFound)
		}))
		req, _ := http.NewRequest("GET", src.URL, nil)
		req.Header.Set("Authorization", "Bearer x")
		resp, err := http.DefaultClient.Do(req)
		src.Close()
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got.Load() != tc.want {
			t.Errorf("redirect to %s: Authorization %q, want %q", tc.to, got.Load(), tc.want)
		}
	}
}

// TestJSONRedirectDoesNotLeakToken checks the same through the client,
// e.g. a 301 for a renamed repository pointing elsewhere.
func TestJSONRedirectDoesNotLeakToken(t *testing.T) {
	var got atomic.Value
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
		fmt.Fprint(w, `{"id":1}`)
	}))
	defer target.Close()
	other := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other+"/run", http.StatusMovedPermanently)
	})
	c, _ := newTestClient(t, mux)
	c.HTTP = nil // the default client
	if _, err := c.GetRun(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if got.Load() != "" {
		t.Fatalf("Authorization %q sent to another host", got.Load())
	}
}

func TestBaseURLTrailingSlash(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":1}`)
	})
	c, srv := newTestClient(t, mux)
	c.BaseURL = srv.URL + "/"
	if _, err := c.GetRun(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerRepoEscaped(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		fmt.Fprint(w, `{"id":1}`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Owner: "o", Repo: "../../x", Auth: StaticToken("t")}
	if _, err := c.GetRun(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if path != "/repos/o/..%2F..%2Fx/actions/runs/1" {
		t.Fatalf("path = %q", path)
	}
}
