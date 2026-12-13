package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"bvflab/internal/board"
)

// Remote runs commands on the agent's host.  All of them are safe to
// repeat (a job is submitted under its own id, once), so RunRetry
// may run one again after a lost connection.
type Remote interface {
	RunRetry(ctx context.Context, stdin []byte, args ...string) ([]byte, error)
}

// Client is the controller's view of the board through the agent.
type Client struct {
	Remote     Remote
	Poll       time.Duration // between status queries
	Timeout    time.Duration // for a job, from submission to report
	HealthWait time.Duration // how long Recover waits for a recovering board
	Log        *slog.Logger
}

func (c *Client) log() *slog.Logger {
	if c.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Log
}

// Run submits j, named by its nonce, and waits for its report.
func (c *Client) Run(ctx context.Context, j board.Job) (board.Report, error) {
	in, args := j.Kernel, []string{"submit", j.Nonce}
	if j.Userland != nil {
		var buf bytes.Buffer
		buf.Grow(len(j.Kernel) + len(j.Userland) + len(j.Script) + 4096)
		if err := WriteSubmission(&buf, Submission{Kernel: j.Kernel, Userland: j.Userland, Script: j.Script}); err != nil {
			return board.Report{}, err
		}
		in, args = buf.Bytes(), append(args, "userland")
	}
	sum := sha256.Sum256(in)
	args = append(args, strconv.Itoa(len(in)), hex.EncodeToString(sum[:]))
	if _, err := c.Remote.RunRetry(ctx, in, args...); err != nil {
		return board.Report{}, fmt.Errorf("submit to the lab agent: %w", err)
	}
	deadline := time.Now().Add(c.Timeout)
	var lastErr error
	for {
		out, err := c.Remote.RunRetry(ctx, nil, "status", j.Nonce)
		var st Status
		if err == nil {
			err = json.Unmarshal(out, &st)
		}
		switch {
		case ctx.Err() != nil:
			c.cancel(j.Nonce)
			return board.Report{}, ctx.Err()
		case err != nil:
			// the connection comes and goes; the job carries on
			lastErr = err
			c.log().Warn("agent status", "job", j.Nonce, "err", err)
		case st.State == Done:
			if j.RawLog != nil {
				if raw, err := c.Remote.RunRetry(ctx, nil, "raw", j.Nonce); err == nil {
					j.RawLog.Write(raw)
				}
			}
			if st.Report == nil {
				st.Report = &board.Report{}
			}
			if st.Error != "" {
				return *st.Report, errors.New(st.Error)
			}
			return *st.Report, nil
		case st.State != Queued && st.State != Running:
			return board.Report{}, fmt.Errorf("lab agent lost the job: %s", st.State)
		}
		if time.Now().After(deadline) {
			c.cancel(j.Nonce)
			if lastErr != nil {
				return board.Report{}, fmt.Errorf("no report from the lab agent within %v: %w", c.Timeout, lastErr)
			}
			return board.Report{}, fmt.Errorf("no report from the lab agent within %v (job %s)", c.Timeout, st.State)
		}
		select {
		case <-ctx.Done():
		case <-time.After(c.Poll):
		}
	}
}

func (c *Client) cancel(id string) {
	ctx, done := context.WithTimeout(context.Background(), time.Minute)
	defer done()
	if _, err := c.Remote.RunRetry(ctx, nil, "cancel", id); err != nil {
		c.log().Warn("agent cancel", "job", id, "err", err)
	}
}

// Recover waits for the agent, which recovers the board itself, to
// report it up or broken.
func (c *Client) Recover(ctx context.Context) (bool, string) {
	deadline := time.Now().Add(c.HealthWait)
	why := ""
	for {
		out, err := c.Remote.RunRetry(ctx, nil, "health")
		var h Health
		if err == nil {
			err = json.Unmarshal(out, &h)
		}
		switch {
		case err != nil:
			why = "lab agent: " + err.Error()
		case h.State == "ok":
			return true, ""
		case h.State == "broken":
			return false, h.Reason
		default:
			why = "board " + h.State
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false, why
		}
		select {
		case <-ctx.Done():
		case <-time.After(c.Poll):
		}
	}
}
