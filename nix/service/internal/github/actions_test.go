package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Trimmed from real responses of GET .../actions/workflows/{id}/runs.
const runsPage = `{
  "total_count": 2,
  "workflow_runs": [
    {
      "id": 1001,
      "name": "kernel",
      "node_id": "WFR_x",
      "head_branch": "riscv-fixes",
      "head_sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "display_title": "Fix the timer",
      "run_number": 12,
      "event": "pull_request",
      "status": "completed",
      "conclusion": "success",
      "workflow_id": 5,
      "html_url": "https://github.com/o/r/actions/runs/1001",
      "pull_requests": [
        {"url": "https://api.github.com/repos/o/r/pulls/7", "id": 99, "number": 7,
         "head": {"ref": "riscv-fixes", "sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "repo": {"id": 1, "url": "x", "name": "r"}},
         "base": {"ref": "main", "sha": "bbbb", "repo": {"id": 1, "url": "x", "name": "r"}}}
      ],
      "created_at": "2026-12-01T10:00:00Z",
      "updated_at": "2026-12-01T10:20:00Z",
      "run_attempt": 2,
      "run_started_at": "2026-12-01T10:00:00Z",
      "repository": {"id": 1, "full_name": "o/r"},
      "head_repository": {"id": 1, "full_name": "o/r"}
    },
    {
      "id": 1002,
      "name": "kernel",
      "head_branch": "main",
      "head_sha": "cccccccccccccccccccccccccccccccccccccccc",
      "display_title": "From a fork",
      "event": "pull_request",
      "status": "completed",
      "conclusion": "failure",
      "html_url": "https://github.com/o/r/actions/runs/1002",
      "pull_requests": [],
      "created_at": "2026-12-01T11:00:00Z",
      "updated_at": "2026-12-01T11:30:00Z",
      "run_attempt": 1,
      "repository": {"id": 1, "full_name": "o/r"},
      "head_repository": {"id": 2, "full_name": "someone/r"}
    }
  ]
}`

func TestListRuns(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/workflows/kernel.yml/runs", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		want := map[string]string{"status": "completed", "created": ">=2026-12-01T00:00:00Z", "per_page": "100"}
		for k, v := range want {
			if q.Get(k) != v {
				t.Errorf("query %s = %q, want %q (raw %q)", k, q.Get(k), v, r.URL.RawQuery)
			}
		}
		fmt.Fprint(w, runsPage)
	})
	c, _ := newTestClient(t, mux)
	since := time.Date(2026, 12, 1, 1, 0, 0, 0, time.FixedZone("CET", 3600))
	runs, err := c.ListRuns(context.Background(), "kernel.yml", RunFilter{Status: "completed", CreatedSince: since})
	if err != nil {
		t.Fatal(err)
	}
	want := []Run{{
		ID: 1001, RunAttempt: 2, Name: "kernel", Event: "pull_request", Status: "completed", Conclusion: "success",
		HeadSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", HeadBranch: "riscv-fixes", HeadRepo: "o/r", Repo: "o/r",
		PullRequests: []RunPR{{Number: 7, HeadSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", HeadRef: "riscv-fixes", BaseRef: "main"}},
		CreatedAt:    time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 1, 10, 20, 0, 0, time.UTC),
		HTMLURL: "https://github.com/o/r/actions/runs/1001", DisplayTitle: "Fix the timer",
	}, {
		ID: 1002, RunAttempt: 1, Name: "kernel", Event: "pull_request", Status: "completed", Conclusion: "failure",
		HeadSHA: "cccccccccccccccccccccccccccccccccccccccc", HeadBranch: "main", HeadRepo: "someone/r", Repo: "o/r",
		CreatedAt: time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 1, 11, 30, 0, 0, time.UTC),
		HTMLURL: "https://github.com/o/r/actions/runs/1002", DisplayTitle: "From a fork",
	}}
	if !reflect.DeepEqual(runs, want) {
		t.Fatalf("runs =\n%+v\nwant\n%+v", runs, want)
	}
	if !runs[1].FromFork() || runs[0].FromFork() {
		t.Fatal("FromFork wrong")
	}
}

func TestListRunsNoFilter(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/workflows/{file}/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "per_page=100" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		if r.PathValue("file") != "a b.yml" {
			t.Errorf("file %q", r.PathValue("file"))
		}
		fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
	})
	c, _ := newTestClient(t, mux)
	runs, err := c.ListRuns(context.Background(), "a b.yml", RunFilter{})
	if err != nil || len(runs) != 0 {
		t.Fatalf("runs %v, err %v", runs, err)
	}
}

func TestListRunsMaxPages(t *testing.T) {
	mux := http.NewServeMux()
	var srvURL string
	var n atomic.Int32
	mux.HandleFunc("GET /repos/o/r/actions/workflows/kernel.yml/runs", func(w http.ResponseWriter, r *http.Request) {
		i := n.Add(1)
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/actions/workflows/kernel.yml/runs?page=%d>; rel="next"`, srvURL, i+1))
		fmt.Fprintf(w, `{"workflow_runs":[{"id":%d}]}`, i)
	})
	c, srv := newTestClient(t, mux)
	srvURL = srv.URL
	runs, err := c.ListRuns(context.Background(), "kernel.yml", RunFilter{MaxPages: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || n.Load() != 2 {
		t.Fatalf("%d runs in %d requests", len(runs), n.Load())
	}
}

func TestGetRunNullFields(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/5", func(w http.ResponseWriter, r *http.Request) {
		// In progress, and the fork it came from has been deleted.
		fmt.Fprint(w, `{"id":5,"status":"in_progress","conclusion":null,"head_repository":null,"pull_requests":null}`)
	})
	c, _ := newTestClient(t, mux)
	run, err := c.GetRun(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(run, Run{ID: 5, Status: "in_progress"}) {
		t.Fatalf("run = %+v", run)
	}
}

func TestListArtifacts(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/1001/artifacts", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total_count":2,"artifacts":[
			{"id":11,"node_id":"x","name":"9front-riscv64-aaaa","size_in_bytes":83886080,
			 "url":"https://api.github.com/repos/o/r/actions/artifacts/11",
			 "archive_download_url":"https://api.github.com/repos/o/r/actions/artifacts/11/zip",
			 "expired":false,"digest":"sha256:0123abcd",
			 "created_at":"2026-12-01T10:15:00Z","updated_at":"2026-12-01T10:15:00Z","expires_at":"2027-03-01T10:15:00Z",
			 "workflow_run":{"id":1001,"repository_id":1,"head_repository_id":1,"head_branch":"riscv-fixes","head_sha":"aaaa"}},
			{"id":12,"name":"9front-amd64-aaaa","size_in_bytes":5,"expired":true,"created_at":"2026-12-01T10:15:00Z","workflow_run":null}
		]}`)
	})
	c, _ := newTestClient(t, mux)
	arts, err := c.ListArtifacts(context.Background(), 1001)
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC)
	want := []Artifact{{
		ID: 11, Name: "9front-riscv64-aaaa", SizeInBytes: 83886080, Digest: "sha256:0123abcd",
		CreatedAt: created, ExpiresAt: time.Date(2027, 3, 1, 10, 15, 0, 0, time.UTC),
		WorkflowRun: ArtifactRun{ID: 1001, HeadSHA: "aaaa", HeadBranch: "riscv-fixes"},
	}, {
		ID: 12, Name: "9front-amd64-aaaa", SizeInBytes: 5, Expired: true, CreatedAt: created,
	}}
	if !reflect.DeepEqual(arts, want) {
		t.Fatalf("artifacts =\n%+v\nwant\n%+v", arts, want)
	}
}

// artifactServers starts an API server on 127.0.0.1 that redirects the
// download to a blob server on localhost, a different host to net/http.
// blob serves the download; the Authorization header the blob server
// saw is stored in *blobAuth.
func artifactServers(t *testing.T, blob http.HandlerFunc) (c *Client, blobAuth *atomic.Value, apiHits *atomic.Int32) {
	t.Helper()
	blobAuth = new(atomic.Value)
	apiHits = new(atomic.Int32)
	bs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blobAuth.Store(r.Header.Get("Authorization"))
		if r.URL.Query().Get("sig") != "s3cr3t" {
			t.Errorf("blob query %q", r.URL.RawQuery)
		}
		blob(w, r)
	}))
	t.Cleanup(bs.Close)
	blobURL := strings.Replace(bs.URL, "127.0.0.1", "localhost", 1)
	if blobURL == bs.URL {
		t.Skip("httptest server not on 127.0.0.1")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/artifacts/11/zip", func(w http.ResponseWriter, r *http.Request) {
		apiHits.Add(1)
		http.Redirect(w, r, blobURL+"/artifacts/11.zip?sv=2024&sig=s3cr3t", http.StatusFound)
	})
	mux.HandleFunc("GET /repos/o/r/actions/artifacts/12/zip", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		fmt.Fprint(w, `{"message":"Artifact has expired"}`)
	})
	mux.HandleFunc("GET /repos/o/r/actions/artifacts/13/zip", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusFound) // no Location
	})
	c, _ = newTestClient(t, mux)
	return c, blobAuth, apiHits
}

func TestDownloadArtifact(t *testing.T) {
	zip := bytes.Repeat([]byte("PK\x03\x04kernel"), 1000)
	c, blobAuth, apiHits := artifactServers(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write(zip)
	})
	var buf bytes.Buffer
	n, err := c.DownloadArtifact(context.Background(), 11, &buf, int64(len(zip)))
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(zip)) || !bytes.Equal(buf.Bytes(), zip) {
		t.Fatalf("got %d bytes", n)
	}
	if apiHits.Load() != 1 {
		t.Fatalf("%d API requests", apiHits.Load())
	}
	if blobAuth.Load() != "" {
		t.Fatalf("blob storage got Authorization %q", blobAuth.Load())
	}
}

// TestDownloadArtifactSameHostRedirect checks that the token stays
// behind even when the redirect points back at the API host.
func TestDownloadArtifactSameHostRedirect(t *testing.T) {
	var auth atomic.Value
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/artifacts/11/zip", func(w http.ResponseWriter, r *http.Request) {
		checkAPIHeaders(t, r, testToken)
		http.Redirect(w, r, "/blob/11.zip", http.StatusFound)
	})
	mux.HandleFunc("GET /blob/11.zip", func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		fmt.Fprint(w, "zip")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Owner: "o", Repo: "r", UserAgent: "bvflab-test", Auth: StaticToken(testToken)}
	var buf bytes.Buffer
	if _, err := c.DownloadArtifact(context.Background(), 11, &buf, 100); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "zip" || auth.Load() != "" {
		t.Fatalf("body %q, Authorization %q", buf.String(), auth.Load())
	}
}

func TestDownloadArtifactTooLarge(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		t.Run(fmt.Sprintf("chunked=%v", chunked), func(t *testing.T) {
			c, _, _ := artifactServers(t, func(w http.ResponseWriter, r *http.Request) {
				if !chunked {
					w.Header().Set("Content-Length", "1000")
				}
				for range 10 {
					w.Write(bytes.Repeat([]byte("x"), 100))
					if chunked {
						w.(http.Flusher).Flush()
					}
				}
			})
			var buf bytes.Buffer
			n, err := c.DownloadArtifact(context.Background(), 11, &buf, 999)
			if err == nil || !strings.Contains(err.Error(), "999") {
				t.Fatalf("err = %v", err)
			}
			if buf.Len() > 999 || n != int64(buf.Len()) {
				t.Fatalf("wrote %d bytes, returned %d", buf.Len(), n)
			}
		})
	}
}

func TestDownloadArtifactExactlyMax(t *testing.T) {
	c, _, _ := artifactServers(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("x"), 500))
		w.(http.Flusher).Flush()
		w.Write(bytes.Repeat([]byte("x"), 500))
	})
	n, err := c.DownloadArtifact(context.Background(), 11, new(bytes.Buffer), 1000)
	if err != nil || n != 1000 {
		t.Fatalf("n %d, err %v", n, err)
	}
}

func TestDownloadArtifactErrors(t *testing.T) {
	c, _, _ := artifactServers(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<?xml version="1.0"?><Error><Code>AuthenticationFailed</Code></Error>`)
	})
	ctx := context.Background()

	// Blob storage refuses: the error must not carry the signed URL.
	_, err := c.DownloadArtifact(ctx, 11, new(bytes.Buffer), 100)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "AuthenticationFailed") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("signed URL in error: %v", err)
	}

	_, err = c.DownloadArtifact(ctx, 12, new(bytes.Buffer), 100)
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusGone || ae.Message != "Artifact has expired" {
		t.Fatalf("err = %v", err)
	}

	if _, err = c.DownloadArtifact(ctx, 13, new(bytes.Buffer), 100); err == nil || !strings.Contains(err.Error(), "Location") {
		t.Fatalf("err = %v", err)
	}

	if _, err = c.DownloadArtifact(ctx, 11, new(bytes.Buffer), 0); err == nil {
		t.Fatal("no error for max 0")
	}
}

func TestDownloadArtifactRefusesOddLocations(t *testing.T) {
	for _, loc := range []string{"file:///etc/passwd", "ftp://x/y", "http://%zz/x"} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /repos/o/r/actions/artifacts/11/zip", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", loc)
			w.WriteHeader(http.StatusFound)
		})
		c, _ := newTestClient(t, mux)
		if _, err := c.DownloadArtifact(context.Background(), 11, new(bytes.Buffer), 100); err == nil {
			t.Errorf("Location %q: no error", loc)
		}
	}
}
