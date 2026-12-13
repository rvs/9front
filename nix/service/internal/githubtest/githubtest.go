// Package githubtest is an in-memory GitHub API for one repository,
// covering what nixy uses, for tests and dry runs of the service.
package githubtest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Run struct {
	ID         int64     `json:"id"`
	RunAttempt int       `json:"run_attempt"`
	Event      string    `json:"event"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	HeadSHA    string    `json:"head_sha"`
	HeadBranch string    `json:"head_branch"`
	HeadRepo   string    `json:"-"` // default the repository
	PR         int       `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
}

type Artifact struct {
	ID    int64
	RunID int64
	Name  string
	Zip   []byte
}

type PR struct {
	Number  int
	HeadSHA string
	HeadRef string
}

type Comment struct {
	ID          int64
	Issue       int
	User        string
	Association string
	Body        string
	At          time.Time
}

// CheckRun is a check run as last written, with the request bodies merged.
type CheckRun struct {
	ID          int64
	Name        string
	HeadSHA     string
	Status      string
	Conclusion  string
	ExternalID  string
	DetailsURL  string
	StartedAt   string
	CompletedAt string
	Title       string
	Summary     string
	Text        string
	Updates     int
}

type Server struct {
	Owner, Repo    string
	InstallationID int64

	mu        sync.Mutex
	Runs      []Run
	Artifacts []Artifact
	PRs       []PR
	Comments  []Comment
	Checks    []*CheckRun
	Posted    []Comment // comments the client made
	Reactions []string  // "<comment id>:<content>"
	Requests  []string  // "METHOD path"
	nextID    int64
}

func (s *Server) id() int64 {
	s.nextID++
	return 1000000 + s.nextID
}

func (s *Server) Lock()   { s.mu.Lock() }
func (s *Server) Unlock() { s.mu.Unlock() }

func (s *Server) full() string { return s.Owner + "/" + s.Repo }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, r.Method+" "+r.URL.Path)
	p := r.URL.Path
	if strings.HasPrefix(p, "/blob/") {
		s.blob(w, strings.TrimPrefix(p, "/blob/"))
		return
	}
	if p == fmt.Sprintf("/app/installations/%d/access_tokens", s.InstallationID) && r.Method == "POST" {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			s.fail(w, 401, "Bad credentials")
			return
		}
		w.WriteHeader(201)
		s.json(w, map[string]any{"token": "ghs_test", "expires_at": time.Now().Add(time.Hour).UTC()})
		return
	}
	prefix := "/repos/" + s.full() + "/"
	if !strings.HasPrefix(p, prefix) {
		s.fail(w, 404, "Not Found")
		return
	}
	if p == prefix+"installation" {
		s.json(w, map[string]any{"id": s.InstallationID})
		return
	}
	if r.Header.Get("Authorization") != "Bearer ghs_test" && r.Header.Get("Authorization") != "token ghs_test" {
		s.fail(w, 401, "Bad credentials")
		return
	}
	el := strings.Split(strings.TrimPrefix(p, prefix), "/")
	route := func(m string, pat ...string) bool {
		if r.Method != m || len(pat) != len(el) {
			return false
		}
		for i := range pat {
			if pat[i] != "*" && pat[i] != el[i] {
				return false
			}
		}
		return true
	}
	switch {
	case route("GET", "actions", "workflows", "*", "runs"):
		s.listRuns(w, r)
	case route("GET", "actions", "runs", "*", "artifacts"):
		s.listArtifacts(w, el[2])
	case route("GET", "actions", "artifacts", "*", "zip"):
		w.Header().Set("Location", "http://"+r.Host+"/blob/"+el[2]+"?sig=secret")
		w.WriteHeader(302)
	case route("POST", "check-runs"):
		s.createCheck(w, r)
	case route("PATCH", "check-runs", "*"):
		s.updateCheck(w, r, el[1])
	case route("GET", "commits", "*", "check-runs"):
		s.listChecks(w, r, el[1])
	case route("GET", "pulls"):
		s.listPRs(w)
	case route("GET", "issues", "comments"):
		s.listComments(w, r)
	case route("POST", "issues", "*", "comments"):
		s.postComment(w, r, el[1])
	case route("POST", "issues", "comments", "*", "reactions"):
		var in struct{ Content string }
		json.NewDecoder(r.Body).Decode(&in)
		s.Reactions = append(s.Reactions, el[2]+":"+in.Content)
		w.WriteHeader(201)
		s.json(w, map[string]any{"id": s.id(), "content": in.Content})
	default:
		s.fail(w, 404, "Not Found")
	}
}

func (s *Server) json(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	w.Write(b)
}

func (s *Server) fail(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	s.json(w, map[string]string{"message": msg})
}

func (s *Server) repo(full string) map[string]any {
	if full == "" {
		full = s.full()
	}
	return map[string]any{"full_name": full}
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	runs := []map[string]any{}
	for i := len(s.Runs) - 1; i >= 0; i-- {
		run := s.Runs[i]
		if status != "" && run.Status != status {
			continue
		}
		prs := []map[string]any{}
		if run.PR != 0 && run.HeadRepo == "" {
			prs = append(prs, map[string]any{"number": run.PR,
				"head": map[string]any{"ref": run.HeadBranch, "sha": run.HeadSHA, "repo": s.repo("")},
				"base": map[string]any{"ref": "main", "sha": "base", "repo": s.repo("")}})
		}
		var concl any
		if run.Conclusion != "" {
			concl = run.Conclusion
		}
		runs = append(runs, map[string]any{
			"id": run.ID, "run_attempt": run.RunAttempt, "name": "kernel", "event": run.Event,
			"status": run.Status, "conclusion": concl, "head_sha": run.HeadSHA, "head_branch": run.HeadBranch,
			"head_repository": s.repo(run.HeadRepo), "repository": s.repo(""), "pull_requests": prs,
			"created_at": run.CreatedAt, "updated_at": run.CreatedAt,
			"html_url": fmt.Sprintf("https://github.com/%s/actions/runs/%d", s.full(), run.ID),
		})
	}
	s.json(w, map[string]any{"total_count": len(runs), "workflow_runs": runs})
}

func (s *Server) listArtifacts(w http.ResponseWriter, run string) {
	arts := []map[string]any{}
	for _, a := range s.Artifacts {
		if strconv.FormatInt(a.RunID, 10) == run {
			arts = append(arts, map[string]any{"id": a.ID, "name": a.Name, "size_in_bytes": len(a.Zip),
				"expired": false, "created_at": time.Now().UTC(), "workflow_run": map[string]any{"id": a.RunID}})
		}
	}
	s.json(w, map[string]any{"total_count": len(arts), "artifacts": arts})
}

func (s *Server) blob(w http.ResponseWriter, id string) {
	for _, a := range s.Artifacts {
		if strconv.FormatInt(a.ID, 10) == id {
			w.Header().Set("Content-Type", "application/zip")
			w.Write(a.Zip)
			return
		}
	}
	w.WriteHeader(404)
}

type checkIn struct {
	Name        string `json:"name"`
	HeadSHA     string `json:"head_sha"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	ExternalID  string `json:"external_id"`
	DetailsURL  string `json:"details_url"`
	StartedAt   string `json:"started_at"`
	CompletedAt string `json:"completed_at"`
	Output      *struct {
		Title, Summary, Text string
	} `json:"output"`
}

func (c *CheckRun) merge(in checkIn) {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&c.Status, in.Status)
	set(&c.Conclusion, in.Conclusion)
	set(&c.ExternalID, in.ExternalID)
	set(&c.DetailsURL, in.DetailsURL)
	set(&c.StartedAt, in.StartedAt)
	set(&c.CompletedAt, in.CompletedAt)
	if in.Conclusion != "" {
		c.Status = "completed"
	}
	if in.Output != nil {
		c.Title, c.Summary, c.Text = in.Output.Title, in.Output.Summary, in.Output.Text
	}
}

func (s *Server) createCheck(w http.ResponseWriter, r *http.Request) {
	var in checkIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name == "" || len(in.HeadSHA) == 0 {
		s.fail(w, 422, "Invalid request")
		return
	}
	c := &CheckRun{ID: s.id(), Name: in.Name, HeadSHA: in.HeadSHA, Status: "queued"}
	c.merge(in)
	s.Checks = append(s.Checks, c)
	w.WriteHeader(201)
	s.json(w, map[string]any{"id": c.ID})
}

func (s *Server) check(id string) *CheckRun {
	for _, c := range s.Checks {
		if strconv.FormatInt(c.ID, 10) == id {
			return c
		}
	}
	return nil
}

func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request, id string) {
	c := s.check(id)
	if c == nil {
		s.fail(w, 404, "Not Found")
		return
	}
	var in checkIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		s.fail(w, 422, "Invalid request")
		return
	}
	c.merge(in)
	c.Updates++
	s.json(w, map[string]any{"id": c.ID})
}

func (s *Server) listChecks(w http.ResponseWriter, r *http.Request, sha string) {
	name := r.URL.Query().Get("check_name")
	out := []map[string]any{}
	for _, c := range s.Checks {
		if c.HeadSHA == sha && (name == "" || c.Name == name) {
			var concl any
			if c.Conclusion != "" {
				concl = c.Conclusion
			}
			out = append(out, map[string]any{"id": c.ID, "name": c.Name, "head_sha": c.HeadSHA, "status": c.Status,
				"conclusion": concl, "external_id": c.ExternalID, "app": map[string]any{"id": 1}})
		}
	}
	s.json(w, map[string]any{"total_count": len(out), "check_runs": out})
}

func (s *Server) listPRs(w http.ResponseWriter) {
	out := []map[string]any{}
	for _, p := range s.PRs {
		out = append(out, map[string]any{"number": p.Number, "title": "pr", "user": map[string]any{"login": "u", "type": "User"},
			"head":       map[string]any{"ref": p.HeadRef, "sha": p.HeadSHA, "repo": s.repo("")},
			"base":       map[string]any{"ref": "main", "sha": "base", "repo": s.repo("")},
			"updated_at": time.Now().UTC(), "html_url": "https://github.com/" + s.full() + "/pull/" + strconv.Itoa(p.Number)})
	}
	s.json(w, out)
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request) {
	var since time.Time
	if v := r.URL.Query().Get("since"); v != "" {
		since, _ = time.Parse(time.RFC3339, v)
	}
	out := []map[string]any{}
	for _, c := range s.Comments {
		if c.At.Before(since) {
			continue
		}
		out = append(out, map[string]any{"id": c.ID, "body": c.Body, "author_association": c.Association,
			"user":       map[string]any{"login": c.User, "type": "User"},
			"issue_url":  fmt.Sprintf("https://api.github.com/repos/%s/issues/%d", s.full(), c.Issue),
			"created_at": c.At, "updated_at": c.At})
	}
	s.json(w, out)
}

func (s *Server) postComment(w http.ResponseWriter, r *http.Request, issue string) {
	var in struct{ Body string }
	b, _ := io.ReadAll(r.Body)
	json.Unmarshal(b, &in)
	n, _ := strconv.Atoi(issue)
	c := Comment{ID: s.id(), Issue: n, User: "bvf-lab[bot]", Association: "NONE", Body: in.Body, At: time.Now().UTC()}
	s.Posted = append(s.Posted, c)
	w.WriteHeader(201)
	s.json(w, map[string]any{"id": c.ID})
}

// ArtifactZip makes what upload-artifact makes of a tarball holding files.
func ArtifactZip(tarball string, files map[string][]byte) ([]byte, error) {
	var tgz bytes.Buffer
	gz := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gz)
	for n, b := range files {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0755, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(b); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	w, err := zw.Create(tarball)
	if err != nil {
		return nil, err
	}
	w.Write(tgz.Bytes())
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return z.Bytes(), nil
}
