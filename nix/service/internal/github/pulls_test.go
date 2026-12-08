package github

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestListOpenPRs(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/pulls", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != "open" || q.Get("per_page") != "100" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		fmt.Fprint(w, `[
			{"number":7,"title":"Fix the timer","state":"open","draft":false,"user":{"login":"alice"},
			 "html_url":"https://github.com/o/r/pull/7","updated_at":"2026-12-01T10:00:00Z",
			 "head":{"ref":"riscv-fixes","sha":"aaaa","repo":{"full_name":"o/r"}},
			 "base":{"ref":"main","sha":"bbbb","repo":{"full_name":"o/r"}}},
			{"number":8,"title":"WIP","draft":true,"user":{"login":"mallory"},
			 "html_url":"https://github.com/o/r/pull/8","updated_at":"2026-12-01T11:00:00Z",
			 "head":{"ref":"main","sha":"cccc","repo":null},
			 "base":{"ref":"main","sha":"bbbb"}}
		]`)
	})
	c, _ := newTestClient(t, mux)
	prs, err := c.ListOpenPRs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []PullRequest{{
		Number: 7, Title: "Fix the timer", Author: "alice", HeadSHA: "aaaa", HeadRef: "riscv-fixes", HeadRepo: "o/r",
		BaseRef: "main", UpdatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), HTMLURL: "https://github.com/o/r/pull/7",
	}, {
		Number: 8, Title: "WIP", Author: "mallory", HeadSHA: "cccc", HeadRef: "main", BaseRef: "main",
		UpdatedAt: time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC), HTMLURL: "https://github.com/o/r/pull/8", Draft: true,
	}}
	if !reflect.DeepEqual(prs, want) {
		t.Fatalf("prs =\n%+v\nwant\n%+v", prs, want)
	}
}

func TestListIssueComments(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/issues/comments", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		want := map[string]string{"since": "2026-12-01T09:00:00Z", "sort": "created", "direction": "asc", "per_page": "100"}
		for k, v := range want {
			if q.Get(k) != v {
				t.Errorf("query %s = %q, want %q", k, q.Get(k), v)
			}
		}
		fmt.Fprint(w, `[
			{"id":501,"html_url":"https://github.com/o/r/pull/7#issuecomment-501",
			 "issue_url":"https://api.github.com/repos/o/r/issues/7","user":{"login":"alice","type":"User"},
			 "author_association":"MEMBER","body":"/retest",
			 "created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-01T10:05:00Z"},
			{"id":502,"issue_url":"weird","user":null,"author_association":"NONE","body":"hi",
			 "created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-01T10:00:00Z"}
		]`)
	})
	c, _ := newTestClient(t, mux)
	since := time.Date(2026, 12, 1, 10, 0, 0, 0, time.FixedZone("CET", 3600))
	cs, err := c.ListIssueComments(context.Background(), since)
	if err != nil {
		t.Fatal(err)
	}
	want := []Comment{{
		ID: 501, Issue: 7, User: "alice", UserType: "User", AuthorAssociation: "MEMBER", Body: "/retest",
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC),
		HTMLURL: "https://github.com/o/r/pull/7#issuecomment-501",
	}, {
		ID: 502, AuthorAssociation: "NONE", Body: "hi",
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}}
	if !reflect.DeepEqual(cs, want) {
		t.Fatalf("comments =\n%+v\nwant\n%+v", cs, want)
	}
}

func TestListIssueCommentsNoSince(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/issues/comments", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("since") {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		fmt.Fprint(w, `[]`)
	})
	c, _ := newTestClient(t, mux)
	if _, err := c.ListIssueComments(context.Background(), time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestIssueNumber(t *testing.T) {
	for in, want := range map[string]int{
		"https://api.github.com/repos/o/r/issues/7":   7,
		"https://api.github.com/repos/o/r/issues/123": 123,
		"https://api.github.com/repos/o/r/issues/":    0,
		"https://api.github.com/repos/o/r/issues/x":   0,
		"https://api.github.com/repos/o/r/pulls/7":    0,
		"": 0,
	} {
		if got := issueNumber(in); got != want {
			t.Errorf("issueNumber(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestCreateIssueComment(t *testing.T) {
	rec := &bodyRecorder{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/o/r/issues/7/comments", func(w http.ResponseWriter, r *http.Request) {
		rec.read(r)
		w.WriteHeader(201)
		fmt.Fprint(w, `{"id":601,"body":"x"}`)
	})
	c, _ := newTestClient(t, mux)
	id, err := c.CreateIssueComment(context.Background(), 7, "Boot **passed** on BeagleV-Fire.")
	if err != nil || id != 601 {
		t.Fatalf("id %d, err %v", id, err)
	}
	if !reflect.DeepEqual(rec.bodies[0], map[string]any{"body": "Boot **passed** on BeagleV-Fire."}) {
		t.Fatalf("body = %s", rec.raw[0])
	}

	if _, err := c.CreateIssueComment(context.Background(), 7, strings.Repeat("x", 70000)); err != nil {
		t.Fatal(err)
	}
	if b := rec.bodies[1]["body"].(string); len(b) > MaxCommentBytes || !strings.HasSuffix(b, truncatedHead) {
		t.Fatalf("long comment: %d bytes", len(b))
	}
}

func TestAddReaction(t *testing.T) {
	rec := &bodyRecorder{t: t}
	var n atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/o/r/issues/comments/501/reactions", func(w http.ResponseWriter, r *http.Request) {
		rec.read(r)
		// 201 the first time, 200 when the reaction already exists.
		if n.Add(1) == 1 {
			w.WriteHeader(201)
		}
		fmt.Fprint(w, `{"id":1,"content":"rocket"}`)
	})
	c, _ := newTestClient(t, mux)
	for range 2 {
		if err := c.AddReaction(context.Background(), 501, "rocket"); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(rec.bodies[0], map[string]any{"content": "rocket"}) {
		t.Fatalf("body = %s", rec.raw[0])
	}
	if err := c.AddReaction(context.Background(), 501, "thumbsup"); err == nil {
		t.Fatal("no error for an invalid reaction")
	}
	if n.Load() != 2 {
		t.Fatalf("%d requests", n.Load())
	}
}
