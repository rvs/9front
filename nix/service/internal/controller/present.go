package controller

import (
	"fmt"
	"strings"

	"bvflab/internal/executor"
	"bvflab/internal/github"
)

// Every word the controller says on GitHub is in this file: the titles
// and summaries of check runs, the comments and the reactions.  What a
// test found is the executor's Report; this is how it is told.

// Reactions to a retest request.
const (
	reactSeen    = "eyes"     // taken
	reactRefused = "confused" // cannot be served
)

// An outcome is how a job ended, as it is told on GitHub.
type outcome struct {
	conclusion string // of the check run: success, failure, neutral or skipped
	verdict    string // of the job in the state: pass, fail, infra, or "" for no test
	title      string
	summary    string
	text       string
}

// waiting is the check run of a job that is queued.
func (r *Runner) waiting() *github.CheckOutput {
	return &github.CheckOutput{Title: "Waiting for the " + r.CheckName, Summary: "Queued for the " + r.CheckName + "."}
}

// testing is the check run of a job that is being tested.
func (r *Runner) testing() *github.CheckOutput {
	return &github.CheckOutput{Title: "Testing", Summary: "Testing on the " + r.CheckName + "."}
}

// retrying is the check run of a job whose test failed in the lab and
// is queued again.
func retrying(reason string) *github.CheckOutput {
	return &github.CheckOutput{Title: "Retrying", Summary: "The lab failed (" + reason + "); trying again."}
}

// cannotRetest is the reply to a retest request that cannot be served.
func (r *Runner) cannotRetest(reason string) string {
	return fmt.Sprintf("%s lab: cannot retest: %s.", r.CheckName, reason)
}

// verdictComment is what a pull request is told of a job's end.
func (r *Runner) verdictComment(sha, runURL string, o outcome) string {
	return fmt.Sprintf("%s lab, %.12s: **%s** — %s\n\n%s", r.CheckName, sha, conclusionWord(o.conclusion), o.title, runURL)
}

func conclusionWord(c string) string {
	switch c {
	case "success":
		return "pass"
	case "failure":
		return "fail"
	}
	return c
}

// notTested is a job that will not be tested, for the reason.
func notTested(reason string) outcome {
	return outcome{conclusion: "skipped", title: "Not tested", summary: reason + "."}
}

// nothing is a job whose artifact has nothing to test.
func nothing(m *missingError) outcome {
	return outcome{conclusion: m.conclusion, title: m.title, summary: m.Error() + "."}
}

// unusable is a job whose artifact cannot be tested: the build's failure.
func unusable(ref *executor.Refusal) outcome {
	return outcome{conclusion: "failure", verdict: string(executor.Fail), title: ref.Title, summary: ref.Detail + "."}
}

// interrupted is a job that was running too often when the lab stopped.
func interrupted() outcome {
	return outcome{conclusion: "neutral", title: "Test interrupted",
		summary: "The lab stopped while testing this kernel, too often to try again."}
}

// reported is a job that was tested.  The summary is what the test
// found and the facts about what was tested; the text is the end of the
// console.
func (r *Runner) reported(runURL string, art executor.Artifact, s executor.Subject, rep executor.Report) outcome {
	o := outcome{verdict: string(rep.Verdict), text: consoleText(rep.Log)}
	secs := rep.Duration.Seconds()
	switch rep.Verdict {
	case executor.Pass:
		o.conclusion, o.title = "success", rep.Title
		if o.title == "" {
			o.title = fmt.Sprintf("Passed in %.0fs", secs)
		}
	case executor.Fail:
		o.conclusion, o.title = "failure", "Failed: "+rep.Reason
	default:
		o.conclusion, o.title = "neutral", "Lab problem: "+rep.Reason
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**", rep.Verdict)
	if rep.Stage != "" {
		fmt.Fprintf(&b, " at stage *%s*", rep.Stage)
	}
	fmt.Fprintf(&b, " after %.1fs: %s\n\n| | |\n|-|-|\n", secs, rep.Reason)
	fmt.Fprintf(&b, "| artifact | %s |\n", cell(art.Name))
	for _, f := range s.Facts {
		fmt.Fprintf(&b, "| %s | %s |\n", strings.NewReplacer("|", "/", "\n", " ").Replace(f.Name), cell(f.Value))
	}
	fmt.Fprintf(&b, "| run | %s |\n", runURL)
	if !rep.Healthy {
		fmt.Fprintf(&b, "\nThe %s did not come back up afterwards: %s\n", r.CheckName, rep.Health)
	}
	o.summary = b.String()
	return o
}

// cell is a value in a table cell, as code.
func cell(v string) string {
	v = strings.NewReplacer("|", "/", "\n", " ", "`", "'").Replace(v)
	return "`" + v + "`"
}

// consoleText is the check run's text: the end of the console in a
// code block, within GitHub's limit.
func consoleText(lines []executor.Line) string {
	const limit = github.MaxOutputBytes - 200
	var out []string
	n := 0
	for i := len(lines) - 1; i >= 0; i-- {
		l := fmt.Sprintf("%8.3f %s\n", lines[i].At.Seconds(), strings.ReplaceAll(lines[i].Text, "```", "`\u200b``"))
		if n+len(l) > limit {
			break
		}
		out = append(out, l)
		n += len(l)
	}
	var b strings.Builder
	if len(out) < len(lines) {
		fmt.Fprintf(&b, "(%d earlier lines are in the lab's log)\n", len(lines)-len(out))
	}
	b.WriteString("```\n")
	for i := len(out) - 1; i >= 0; i-- {
		b.WriteString(out[i])
	}
	b.WriteString("```\n")
	return b.String()
}
