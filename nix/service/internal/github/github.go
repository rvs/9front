// Package github is the service's small client for the GitHub REST API.
//
// It covers what the lab needs: finding completed workflow runs and
// downloading their artifacts, reporting results as check runs, and
// reading and answering pull request comments.  It authenticates as a
// GitHub App (see AppAuth) and takes care never to send the token
// anywhere but the API host: artifact downloads follow the redirect to
// blob storage by hand without credentials, and pagination links to
// other hosts are refused.
package github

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

const (
	DefaultBaseURL          = "https://api.github.com"
	DefaultUserAgent        = "bvflab"
	DefaultMaxPages         = 10
	DefaultMaxResponseBytes = 10 << 20

	apiVersion = "2022-11-28"
	perPage    = "100"
)

// TokenSource supplies the bearer token for API requests.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// StaticToken is a fixed token, e.g. a personal access token for tests.
type StaticToken string

func (t StaticToken) Token(context.Context) (string, error) { return string(t), nil }

// Client calls the API for one repository.
type Client struct {
	BaseURL     string // default DefaultBaseURL
	Owner, Repo string
	UserAgent   string       // default DefaultUserAgent
	HTTP        *http.Client // default http.DefaultClient
	// Auth supplies the token.  If it also has an Invalidate method,
	// that is called when the API answers 401 so the next request
	// fetches a fresh token.
	Auth TokenSource
	// MaxPages caps every paginated listing; default DefaultMaxPages.
	// Listings stop quietly at the cap.
	MaxPages int
	// MaxResponseBytes caps JSON responses; default DefaultMaxResponseBytes.
	MaxResponseBytes int64
	Now              func() time.Time // for rate limit resets; default time.Now
}

// APIError is a non-2xx answer from the API.
type APIError struct {
	Method           string
	Path             string // URL path, without the query
	StatusCode       int
	Message          string // GitHub's message, with any validation details
	DocumentationURL string
	// RateLimited is set for 429 and for 403 answers that are about
	// the primary or secondary rate limit.  RetryAfter is then how long
	// GitHub asks us to wait.
	RateLimited bool
	RetryAfter  time.Duration
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("github: %s %s: %d %s", e.Method, e.Path, e.StatusCode, http.StatusText(e.StatusCode))
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.RateLimited {
		s += fmt.Sprintf(" (rate limited, retry after %v)", e.RetryAfter)
	}
	return s
}

// RetryAfter reports whether err is a rate limit error and how long to
// wait before trying again.
func RetryAfter(err error) (time.Duration, bool) {
	var ae *APIError
	if errors.As(err, &ae) && ae.RateLimited {
		return ae.RetryAfter, true
	}
	return 0, false
}

// maxErrorBody caps how much of an error response is read and kept.
const (
	maxErrorBody    = 64 << 10
	maxErrorMessage = 200
)

// secondaryWait is GitHub's advice for a secondary rate limit without
// a Retry-After header: wait at least a minute.
const secondaryWait = time.Minute

// parseError turns a non-2xx response into an *APIError.
func parseError(resp *http.Response, now time.Time) *APIError {
	e := &APIError{Method: resp.Request.Method, Path: resp.Request.URL.Path, StatusCode: resp.StatusCode}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	var msg struct {
		Message          string `json:"message"`
		DocumentationURL string `json:"documentation_url"`
		Errors           []struct {
			Resource string `json:"resource"`
			Field    string `json:"field"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &msg) == nil && msg.Message != "" {
		e.Message = msg.Message
		e.DocumentationURL = msg.DocumentationURL
		var details []string
		for _, d := range msg.Errors {
			var parts []string
			for _, p := range []string{d.Resource, d.Field, d.Code, d.Message} {
				if p != "" {
					parts = append(parts, p)
				}
			}
			details = append(details, strings.Join(parts, " "))
		}
		if len(details) > 0 {
			e.Message += " (" + strings.Join(details, "; ") + ")"
		}
	} else {
		e.Message = truncateHead(strings.TrimSpace(string(body)), maxErrorMessage)
	}

	h := resp.Header
	switch {
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && (h.Get("Retry-After") != "" ||
			h.Get("X-RateLimit-Remaining") == "0" ||
			strings.Contains(strings.ToLower(e.Message), "rate limit")):
		e.RateLimited = true
	}
	if !e.RateLimited {
		return e
	}
	if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil && s >= 0 {
		e.RetryAfter = time.Duration(s) * time.Second
	} else if r, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && h.Get("X-RateLimit-Remaining") == "0" {
		e.RetryAfter = max(time.Unix(r, 0).Sub(now), 0)
	} else {
		e.RetryAfter = secondaryWait
	}
	return e
}

// newRequest builds an API request with GitHub's headers.  in, if not
// nil, is sent as JSON.
func newRequest(ctx context.Context, method, u string, in any, token, userAgent string) (*http.Request, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, fmt.Errorf("github: encode request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+token)
	return req, nil
}

// decode reads a JSON response of at most limit bytes into out, or the
// error it carries.
func decode(resp *http.Response, out any, limit int64, now time.Time) error {
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return parseError(resp, now)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("github: %s %s: read response: %w", resp.Request.Method, resp.Request.URL.Path, err)
	}
	if int64(len(body)) > limit {
		return fmt.Errorf("github: %s %s: response too large (over %d bytes)", resp.Request.Method, resp.Request.URL.Path, limit)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("github: %s %s: decode response: %w", resp.Request.Method, resp.Request.URL.Path, err)
	}
	return nil
}

// redactURL hides a URL's query, which for signed blob URLs is a
// credential, from errors that would end up in logs.
func redactURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			u.RawQuery, u.User = "", nil
			ue.URL = u.String()
		}
	}
	return err
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) base() string {
	if c.BaseURL == "" {
		return DefaultBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

// repoPath returns /repos/{owner}/{repo} followed by the escaped
// elements.
func (c *Client) repoPath(elem ...string) string {
	var b strings.Builder
	b.WriteString("/repos/")
	b.WriteString(url.PathEscape(c.Owner))
	b.WriteString("/")
	b.WriteString(url.PathEscape(c.Repo))
	for _, e := range elem {
		b.WriteString("/")
		b.WriteString(url.PathEscape(e))
	}
	return b.String()
}

// newRequest builds an authenticated request; u is a path below
// BaseURL or an absolute URL already checked to be on the API host.
func (c *Client) newRequest(ctx context.Context, method, u string, in any) (*http.Request, error) {
	if strings.HasPrefix(u, "/") {
		u = c.base() + u
	}
	if c.Auth == nil {
		return nil, errors.New("github: no Auth")
	}
	tok, err := c.Auth.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("github: token: %w", err)
	}
	return newRequest(ctx, method, u, in, tok, c.UserAgent)
}

// send does req and drops a token the API rejected.
func (c *Client) send(req *http.Request, hc *http.Client) (*http.Response, error) {
	resp, err := hc.Do(req)
	if err != nil {
		return nil, redactURL(err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		if inv, ok := c.Auth.(interface{ Invalidate() }); ok {
			inv.Invalidate()
		}
	}
	return resp, nil
}

// call sends one request and decodes the JSON answer into out.
func (c *Client) call(ctx context.Context, method, u string, in, out any) (http.Header, error) {
	req, err := c.newRequest(ctx, method, u, in)
	if err != nil {
		return nil, err
	}
	resp, err := c.send(req, c.httpClient())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	limit := c.MaxResponseBytes
	if limit <= 0 {
		limit = DefaultMaxResponseBytes
	}
	if err := decode(resp, out, limit, c.now()); err != nil {
		return nil, err
	}
	return resp.Header, nil
}

// paginate GETs path with query q and follows rel="next" links for at
// most maxPages pages (c.MaxPages if 0), collecting items(page) from
// each page decoded as P.
func paginate[P any, T any](ctx context.Context, c *Client, path string, q url.Values, maxPages int, items func(*P) []T) ([]T, error) {
	if maxPages <= 0 {
		maxPages = c.MaxPages
	}
	if maxPages <= 0 {
		maxPages = DefaultMaxPages
	}
	base, err := url.Parse(c.base())
	if err != nil {
		return nil, fmt.Errorf("github: base URL: %w", err)
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", perPage)
	u := path + "?" + q.Encode()
	var all []T
	for range maxPages {
		var page P
		h, err := c.call(ctx, "GET", u, nil, &page)
		if err != nil {
			return all, err
		}
		all = append(all, items(&page)...)
		next := nextLink(h.Get("Link"))
		if next == "" {
			break
		}
		nu, err := url.Parse(next)
		if err != nil || nu.Scheme != base.Scheme || nu.Host != base.Host || nu.User != nil {
			return all, fmt.Errorf("github: GET %s: next page link not on %s", path, base.Host)
		}
		u = nu.String()
	}
	return all, nil
}

// nextLink returns the rel="next" target of an RFC 8288 Link header.
func nextLink(h string) string {
	for h != "" {
		h = strings.TrimLeft(h, " \t,")
		if !strings.HasPrefix(h, "<") {
			return ""
		}
		end := strings.IndexByte(h, '>')
		if end < 0 {
			return ""
		}
		target := h[1:end]
		h = h[end+1:]
		// Parameters run to the next comma outside quotes.
		params, rest := h, ""
		inQuote := false
		for i := 0; i < len(h); i++ {
			if h[i] == '"' {
				inQuote = !inQuote
			} else if h[i] == ',' && !inQuote {
				params, rest = h[:i], h[i:]
				break
			}
		}
		h = rest
		for _, p := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "rel") {
				continue
			}
			for _, rel := range strings.Fields(strings.Trim(strings.TrimSpace(v), `"`)) {
				if strings.EqualFold(rel, "next") {
					return target
				}
			}
		}
	}
	return ""
}

// timeParam formats t the way GitHub's query parameters want it.
func timeParam(t time.Time) string { return t.UTC().Format(time.RFC3339) }
