package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MaxCommentBytes is GitHub's limit on a comment body, documented as
// 65536 characters.
const MaxCommentBytes = 65536

// PullRequest is an open pull request.
type PullRequest struct {
	Number    int
	Title     string
	Author    string // login
	HeadSHA   string
	HeadRef   string
	HeadRepo  string // full name; empty if the head repository was deleted
	BaseRef   string
	UpdatedAt time.Time
	HTMLURL   string
	Draft     bool
}

func (p *PullRequest) UnmarshalJSON(b []byte) error {
	var w struct {
		Number    int       `json:"number"`
		Title     string    `json:"title"`
		User      *user     `json:"user"`
		Head      gitRef    `json:"head"`
		Base      gitRef    `json:"base"`
		UpdatedAt time.Time `json:"updated_at"`
		HTMLURL   string    `json:"html_url"`
		Draft     bool      `json:"draft"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*p = PullRequest{
		Number: w.Number, Title: w.Title, Author: w.User.login(),
		HeadSHA: w.Head.SHA, HeadRef: w.Head.Ref, HeadRepo: w.Head.Repo.fullName(), BaseRef: w.Base.Ref,
		UpdatedAt: w.UpdatedAt, HTMLURL: w.HTMLURL, Draft: w.Draft,
	}
	return nil
}

type user struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u *user) login() string {
	if u == nil {
		return ""
	}
	return u.Login
}

// ListOpenPRs lists the repository's open pull requests.
func (c *Client) ListOpenPRs(ctx context.Context) ([]PullRequest, error) {
	return paginate(ctx, c, c.repoPath("pulls"), url.Values{"state": {"open"}}, 0,
		func(p *[]PullRequest) []PullRequest { return *p })
}

// Comment is a comment on an issue or pull request.
type Comment struct {
	ID       int64
	Issue    int    // issue or pull request number; 0 if unknown
	User     string // login; empty for a deleted account ("ghost")
	UserType string // User, Bot, Organization
	// AuthorAssociation is the author's relation to the repository:
	// OWNER, MEMBER, COLLABORATOR, CONTRIBUTOR, NONE, ...
	AuthorAssociation string
	Body              string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	HTMLURL           string
}

func (c *Comment) UnmarshalJSON(b []byte) error {
	var w struct {
		ID                int64     `json:"id"`
		IssueURL          string    `json:"issue_url"`
		User              *user     `json:"user"`
		AuthorAssociation string    `json:"author_association"`
		Body              string    `json:"body"`
		CreatedAt         time.Time `json:"created_at"`
		UpdatedAt         time.Time `json:"updated_at"`
		HTMLURL           string    `json:"html_url"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*c = Comment{
		ID: w.ID, Issue: issueNumber(w.IssueURL), User: w.User.login(),
		AuthorAssociation: w.AuthorAssociation, Body: w.Body,
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, HTMLURL: w.HTMLURL,
	}
	if w.User != nil {
		c.UserType = w.User.Type
	}
	return nil
}

// issueNumber parses the number from an issue's API URL,
// .../repos/{owner}/{repo}/issues/{number}.
func issueNumber(u string) int {
	i := strings.LastIndex(u, "/issues/")
	if i < 0 {
		return 0
	}
	n, err := strconv.Atoi(u[i+len("/issues/"):])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ListIssueComments lists comments on the repository's issues and pull
// requests updated at or after since (all if zero), oldest created
// first.  An edited old comment shows up again, so callers should
// remember the IDs they have handled.
func (c *Client) ListIssueComments(ctx context.Context, since time.Time) ([]Comment, error) {
	q := url.Values{"sort": {"created"}, "direction": {"asc"}}
	if !since.IsZero() {
		q.Set("since", timeParam(since))
	}
	return paginate(ctx, c, c.repoPath("issues", "comments"), q, 0,
		func(p *[]Comment) []Comment { return *p })
}

// CreateIssueComment comments on an issue or pull request and returns
// the comment's ID.  A body over MaxCommentBytes is truncated.
func (c *Client) CreateIssueComment(ctx context.Context, issue int, body string) (int64, error) {
	in := struct {
		Body string `json:"body"`
	}{truncateHead(body, MaxCommentBytes)}
	var resp struct {
		ID int64 `json:"id"`
	}
	if _, err := c.call(ctx, "POST", c.repoPath("issues", strconv.Itoa(issue), "comments"), &in, &resp); err != nil {
		return 0, err
	}
	return resp.ID, nil
}

var reactions = set("+1", "-1", "laugh", "confused", "heart", "hooray", "rocket", "eyes")

// AddReaction reacts to an issue or pull request comment, e.g. with
// "eyes" to acknowledge a command.  Adding an existing reaction again
// succeeds.
func (c *Client) AddReaction(ctx context.Context, commentID int64, content string) error {
	if !reactions[content] {
		return fmt.Errorf("github: bad reaction %q", content)
	}
	in := struct {
		Content string `json:"content"`
	}{content}
	_, err := c.call(ctx, "POST", c.repoPath("issues", "comments", itoa(commentID), "reactions"), &in, nil)
	return err
}
