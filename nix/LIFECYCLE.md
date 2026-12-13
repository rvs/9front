# The life of the controller

What the controller does, in what order, to whom, and what it logs as it
does it.

The controller (`service/internal/controller`) is the GitHub half of the
lab: it finds builds worth testing, has each tested, and tells GitHub how
it went.  It knows nothing of how a test is done.  That is the other half,
anything that is an `executor.Executor` (`service/internal/executor`):
the agent and the BeagleV-Fire in production (`internal/boardexec`), a
fake in the controller's tests (`executortest.Fake`).  This file is the
contract between the two and the account of the controller's life.  It
cannot go out of date: the traces in it are what Go tests make the
controller do, and the tests fail when the traces or the table of events
here say something else (see the end).

## The two sides

```text
  GitHub                 controller                       executor (the test side)

  runs, pull requests,   Poll: plan, announce
  comments               Step: take a job
  artifacts              Execute:
                                  --- Inspect(artifact) ------->
                                  <-- Subject, or a refusal ----
                                  --- Run(request) ------------>
                                  <-- Report -------------------
                                  --- Recover() --------------->
  check runs, comments,  report the outcome
  reactions
```

Only package `executor` is known to both.  `internal/executor/boundary_test.go`
checks it: the controller imports nothing of the test side (not
`boardexec`, not the agent, the board, QEMU), the test side nothing of
GitHub (not `github`, `state`, `controller`), and the only packages that
import both are `cmd/nixy`, which wires them, and `internal/integration`,
a test that wires the real GitHub client, against a fake GitHub server,
to the real `boardexec` over a fake board.

### What crosses it

An executor tests artifacts: zip files that the controller downloaded
from a build and keeps until the job is over.  It reads them, never
writes or removes them, and keeps nothing of them after it returns.  It
has three calls, used by one goroutine at a time:

| call | when the controller makes it | gives | gets back |
|-|-|-|-|
| `Inspect(ctx, Artifact)` | when it announces a job, and again when it starts it | the zip's name and path | a `Subject` (facts to show: the kernel, its checksum, its size), or a `*Refusal`, or another error |
| `Run(ctx, Request)` | to test a job that `Inspect` accepted | the job's key, to name the executor's records, and the artifact | a `Report` |
| `Recover(ctx)` | before the first job after a restart, after a job whose report says the test bed is unhealthy, and again every `BrokenDelay` while it is down | nothing | whether the test bed is usable, and if not, why |

`Inspect` is cheap and repeatable and does not touch the test bed.  Its
refusals are the executor's answer to "is there anything to test?":

| refusal | meaning | the controller |
|-|-|-|
| `NothingToTest` | the artifact is sound and has nothing for this executor | reports nothing: skips the job; answers a retest request |
| `Unusable` | there is something, and it cannot be tested: the build is broken | completes the check run with `failure`, without a try |
| any other error | the artifact could not be read: the lab's trouble | an `infra` result, which counts as a try |

`Run` returns a `Report` even when the lab itself failed.  Its error is
only for `ctx` having ended, which abandons the test and leaves the test
bed in an unknown state.  The `Verdict` is `pass`, `fail` (what was
tested failed) or `infra` (the lab failed; it says nothing of the build).
The rest is for the report on GitHub: `Reason`, `Title` of a pass (else
the controller's), `Stage`, `Duration`, `Log`, and `Healthy` with `Health`.
If `Run` returns another error, or a report that does not `Validate`,
the controller takes it as an `infra` result with the test bed in doubt.

What the controller makes of each result:

| result | check run | job | counts as a try |
|-|-|-|-|
| `pass` | `success`, titled by the report or "Passed in 20s" | done | yes |
| `fail` | `failure`, "Failed: reason" | done | yes |
| `infra`, tries left | `queued`, "Retrying" | queued | yes |
| `infra`, no tries left | `neutral`, "Lab problem: reason" | done | yes |
| refusal `Unusable` | `failure`, the refusal's title | done | no |
| refusal `NothingToTest` at the announcement | none | skipped | no |
| refusal `NothingToTest` at the start, with a check run | `neutral`, the refusal's title | done | no |
| `ctx` ended in `Run` | none: the job stays running | running | yes |

An executor is correct when it passes `executortest.Conformance`, which
holds it to the contract of package `executor`; `boardexec` does.

### What the controller asks of GitHub

Two small interfaces, `Lister` for polling and `GitHub` for the rest,
which the real client (`internal/github`) and a fake both satisfy:

| call | made by | for |
|-|-|-|
| `ListRuns`, `ListOpenPRs`, `ListIssueComments` | `Poll` | the completed runs of the workflow, the open pull requests (to tell which a run belongs to, and that a retest request is on one), the comments since the last poll |
| `ListCheckRuns` | announcing | has this app reported this job already |
| `ListArtifacts`, `DownloadArtifact` | announcing, starting | the run's build, once: the controller keeps its copy while the job is pending |
| `CreateCheckRun`, `UpdateCheckRun` | announcing, starting, retrying, finishing, closing | the job's check run, `queued`, `in_progress`, `completed` |
| `CreateIssueComment` | answering, finishing | a reply to a retest request that cannot be served; the verdict on a pull request |
| `AddReaction` | announcing, answering | eyes on a retest request taken, confused on one that cannot be |

Every word that the controller says on GitHub, the titles and summaries
of check runs, the comments, the reactions, is in `present.go`.

## The life of a job

A job is a run to test (`run:<run id>:<attempt>`), or a retest request
(`retest:<comment id>`).  Jobs of one group (one pull request, or one
branch of one event) supersede each other: of those queued, only the
newest is tested.  `state.json` keeps each job's state across restarts.

```text
 found --> queued --started--> running --finished--> done
             |  ^                |  |
             |  +-----retry------+  +-- restart: stays running (resumed)
             |
             +-- known, skipped --------> skipped
             +-- superseded ------------> superseded

 refused --> skipped            (a retest request that cannot be served)
```

The state is saved before GitHub is told, so a restart finds the job as
the controller left it.  The check run on GitHub follows the job:

| job | check run |
|-|-|
| `found` | none yet |
| `announced` | created: `queued`, "Waiting for the BeagleV-Fire" |
| `started` | `in_progress`, "Testing" (created if the job had none) |
| `retry` | `queued`, "Retrying" |
| `finished` | `completed`: `success`, `failure`, `neutral` or `skipped` |
| `superseded` | `completed`: `skipped`, "Not tested" (if it had one) |
| `skipped`, `known`, `refused` | none (of a `known` job, GitHub's own) |

A job's check run is named by the job's key (`external_id`), which is how
`ListCheckRuns` tells that this app has reported on it.

## The life of the controller

`nixy serve` loads its configuration, takes the board's lock, loads the
state, builds the executor (`boardexec` over the agent) and runs
`Service.Run` until SIGINT or SIGTERM.

```text
Run:
    serving                     (the interval, the pending jobs)
    Start: a job that was running is resumed, and the test bed
           is recovered before the next test
    loop:
        Poll                    (poll-failed, if it fails)
        Step                    (step-failed, if it fails)
        ctx done?   stopped, return
        a job ran, without an error?  loop at once
        else sleep the interval, or as long as GitHub asked (stopped, if ctx ends)
```

**Poll** announces what is new:

1. List the completed runs, the open pull requests and the comments
   since the last poll.  A failure ends the poll.
2. `Plan` turns runs and retest requests into jobs, oldest first, as
   the policy of the configuration allows: runs of the repository
   (those of forks if `allow_forks`), of the events push, pull request
   and dispatch, newer than `max_age`, concluded success or failure,
   and not of a commit that another run has a job for (but another
   attempt of a run is a rerun, and is tested); retest requests on an
   open pull request, from an author association that is `trusted`.
   `nixy plan` shows what it would do now.
3. Each new job is stored, `found`; each retest request that cannot be
   served is stored as skipped, so that it is answered once.  Of the
   queued jobs of a group, all but the newest are superseded.  Finished
   jobs older than `Keep` are forgotten.  The state is saved.
4. Each new job still queued is announced: `ListCheckRuns` (is it
   `known`?), the artifact, `Inspect` (is it `skipped`?), a queued check
   run (`announced`), and for a retest request the eyes reaction.
5. Each retest request that cannot be served is `refused`: a confused
   reaction and a comment.
6. Each job superseded is `superseded`: its check run, if it has one, is
   completed `skipped`.
7. Artifacts that belong to no pending job are removed.

**Step** runs the next job, if it can:

1. It takes the first pending job (a running one, then the oldest).  If
   there is none, nothing happens.
2. If the job is running and has used up its tries (`MaxTries`), the
   restarts ended each of them: `interrupted`, and the job is finished
   `neutral`.
3. If the test bed is to be recovered (after a restart, or a test that
   left it unhealthy, or because it is down), and it has been down for
   less than `BrokenDelay` since the last attempt, nothing happens.
   Otherwise `recovering`, and `Recover`: if it fails, `down` (once, the
   first time), and the step ends; if it works, `up` (if it was down).
4. `Execute` the job: `started`, the artifact (the controller's copy, or
   downloaded again), `Inspect`, the check run `in_progress`, `Run`; then
   `retry` or `finished`, as in the table above.
5. A report that says the test bed is not healthy makes the next step
   recover it first.

A step that ran a job without an error is followed at once by the next
poll and step, until there is nothing to do.

## Events

Each step above is an event: a log record whose message is the event's
name, logged once, at the moment the step is done, with the attributes
`job` (the key) and `state` (the job's state after the step), if it
concerns a job, and then its own.  In the journal (`journalctl -fu
bvf-lab`) one looks like this:

    level=INFO msg=finished job=run:12:1 state=done conclusion=success title="Booted in 20s"

The events of a job come first, in the order of its life; then those of
the controller and the test bed.  "Calls" are those the controller makes
as part of the step, around the event as the traces below show; the
state is saved before any call that tells GitHub.

<!-- events -->
| event | level | logged when | attributes | job after | calls |
|-|-|-|-|-|-|
| `found` | info | a run or a retest request is worth a test | sha, branch, pr | queued | none yet; all the jobs of a poll are found before the first is announced |
| `refused` | info | a retest request cannot be served: no open pull request, or no run of its head to test | pr, reason | skipped | then `AddReaction` confused and `CreateIssueComment` on the issue |
| `known` | info | GitHub has a completed check run of this app with the job's key already | check_run | skipped | after `ListCheckRuns`; none else |
| `announced` | info | the job's check run is created | check_run | queued | after `CreateCheckRun` (`queued`) and, for a retest request, `AddReaction` eyes; before it, `ListCheckRuns`, the artifact and `Inspect` |
| `skipped` | info | there is nothing to test: no unexpired build in the run, or the executor refuses it as `NothingToTest` | reason | skipped | after `ListArtifacts` (and `Inspect`, if there was a build); no check run is made; for a retest request then `AddReaction` confused and `CreateIssueComment` |
| `superseded` | info | a newer queued job of the group has come | reason | superseded | then `UpdateCheckRun` `completed`, `skipped`, if it has a check run |
| `started` | info | a test of the job begins | tries (the tests made before) | running | then the artifact if it is not kept, `Inspect`, `UpdateCheckRun` `in_progress` (`CreateCheckRun` if it has none), `Run` |
| `retry` | warn | the test ended in `infra` and there are tries left | tries, reason | queued | then `UpdateCheckRun` `queued` |
| `interrupted` | warn | a running job has used up its tries, because restarts ended them | tries | running | then `finished`; the executor is not called |
| `finished` | info | the verdict is final | conclusion, title | done, or skipped if the conclusion is `skipped` | then `UpdateCheckRun` `completed` (`CreateCheckRun` if the job has none), and `CreateIssueComment` on the pull request if the job is a retest request, or the test failed and `comment_on_pr` is set |
| `unreported` | error | GitHub did not take what the controller told it about the end of a job | err | as it was | after the failed call; it is not repeated |
| `reaction-failed` | warn | a reaction on a retest request did not go through | content, err | as it was | after the failed `AddReaction`; the job goes on |
| `serving` | info | the controller starts to run | interval, pending (the jobs that are queued or running) | | none |
| `resumed` | warn | a job was running when the controller started: the test bed is in doubt | tries | running | the test bed is recovered before the next job |
| `recovering` | info | the test bed is about to be brought back, because the controller restarted (`restart`), a test left it `unhealthy`, or it is `down` | because | | then `Recover` |
| `down` | error | `Recover` failed; once for each time the test bed goes down | why | | none; no job is run until `Recover` works, which is tried again after `BrokenDelay` |
| `up` | info | `Recover` worked after the test bed was down | | | none; the job goes on |
| `poll-failed` | warn | a poll failed, because GitHub or the state did | err | | none; a failure in listing ends the poll, a failure in announcing a job leaves the others to be announced |
| `step-failed` | warn | a step failed, because GitHub or the state did | err | | none; the job stays as it was, to be taken again |
| `stopped` | info | `ctx` ended: the controller returns | why | | none; a test under way is abandoned (see `restart`) |
<!-- end events -->

### Reading a trace

A trace is the record of a scenario: a short story run against a fake
GitHub and a fake executor, which write down what the controller does,
in order.

| line | is |
|-|-|
| `# poll`, `# step` | the scenario calls `Poll`, or `Step`, as `Run` does |
| `# 5m0s later` | the clock moves on |
| `# restart` | the program starts again, with the state of its file |
| `gh Call args` | a call on GitHub; `-> error: ...` if it failed |
| `exec Call args` | a call on the executor, with what it answered |
| `event [warn or error] name key=value ...` | an event, as the table above describes |
| `sleep 1m0s` | the loop waits |

The scenarios follow.  GitHub is a fake that answers what the scenario
set up; the executor is `executortest.Fake`, which reports what it is
told to.

## Scenarios

### A passing test

A push run whose build the executor accepts, and whose test passes. Poll finds the run, downloads its artifact once, asks the executor to `Inspect` it and announces a queued check run; Step starts the job (`Inspect` again, which is cheap), marks the check run in progress, calls `Run`, and completes the check run. A push has no pull request, so there is no comment.

<!-- trace: pass -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
# step
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=run:1:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=1 status=completed conclusion=success title="Booted in 20s"
```
<!-- end -->

### A failing test

A pull request's run whose test fails, with `comment_on_pr` set: the check run completes with `failure`, and the pull request gets a comment. (Without the setting, only a retest request gets a comment.)

<!-- trace: fail -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=feature pr=5
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
# step
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=fail healthy=true
event finished job=run:1:1 state=done conclusion=failure title="Failed: kernel printed \"panic: fault\""
gh UpdateCheckRun check_run=1 status=completed conclusion=failure title="Failed: kernel printed \"panic: fault\""
gh CreateIssueComment issue=5 body="BeagleV-Fire lab, abc: **fail** — Failed: kernel printed \"panic: fault\"\n\nhttps://github.com/run/abc"
```
<!-- end -->

### A retest request

`/bvf-lab retest` from a trusted user on a pull request that was tested. The request is a job of its own (`retest:<comment id>`), taken with an eyes reaction when it is announced, tested again, and answered with a comment on the pull request whatever the verdict.

<!-- trace: retest -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=retest:100 state=queued sha=abc branch=feature pr=5
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=retest:100 status=queued title="Waiting for the BeagleV-Fire" -> check_run=2
gh AddReaction comment=100 content=eyes
event announced job=retest:100 state=queued check_run=2
# step
event started job=retest:100 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=2 status=in_progress title="Testing"
exec Run job=retest:100 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=retest:100 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=2 status=completed conclusion=success title="Booted in 20s"
gh CreateIssueComment issue=5 body="BeagleV-Fire lab, abc: **pass** — Booted in 20s\n\nhttps://github.com/run/abc"
```
<!-- end -->

### Retest requests that cannot be served

A retest request on something that is not an open pull request, and the same words from a stranger, who is not trusted. The request is answered once, with a confused reaction and a comment, and not tested; it is remembered, so the second poll lists it again and does nothing. The stranger's comment is no request: it leaves no trace at all.

<!-- trace: retest-refused -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event refused job=retest:100 state=skipped pr=77 reason="#77 is not an open pull request"
gh AddReaction comment=100 content=confused
gh CreateIssueComment issue=77 body="BeagleV-Fire lab: cannot retest: #77 is not an open pull request."
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
```
<!-- end -->

### A reaction that fails

GitHub refuses the eyes reaction. It is a courtesy: `reaction-failed` is logged and the job goes on as if it had gone through.

<!-- trace: reaction-fails -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=retest:100 state=queued sha=abc branch=feature pr=5
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=retest:100 status=queued title="Waiting for the BeagleV-Fire" -> check_run=2
gh AddReaction comment=100 content=eyes -> error: 403 Forbidden
event warn reaction-failed job=retest:100 state=queued content=eyes err="403 Forbidden"
event announced job=retest:100 state=queued check_run=2
# step
event started job=retest:100 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=2 status=in_progress title="Testing"
exec Run job=retest:100 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=retest:100 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=2 status=completed conclusion=success title="Booted in 20s"
gh CreateIssueComment issue=5 body="BeagleV-Fire lab, abc: **pass** — Booted in 20s\n\nhttps://github.com/run/abc"
```
<!-- end -->

### Nothing to test

A build that has nothing for this executor (the build is older than the board's kernel). `Inspect` refuses it as `NothingToTest`: the run is skipped without a word on GitHub, so that commits that cannot be tested are not marked as if they had failed. The same build asked for with a retest request is skipped too, and the request is answered, because someone is waiting for a word.

<!-- trace: nothing-to-test -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=feature pr=5
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> refused kind=nothing-to-test
event skipped job=run:1:1 state=skipped reason="9front-riscv64-abc has no riscv64/9bvf in riscv64.tar.gz"
# step
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=retest:100 state=queued sha=abc branch=feature pr=5
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> refused kind=nothing-to-test
event skipped job=retest:100 state=skipped reason="9front-riscv64-abc has no riscv64/9bvf in riscv64.tar.gz"
gh AddReaction comment=100 content=confused
gh CreateIssueComment issue=5 body="BeagleV-Fire lab: cannot retest: 9front-riscv64-abc has no riscv64/9bvf in riscv64.tar.gz."
```
<!-- end -->

### No build

A run that has no unexpired build artifact, as one whose build failed or whose artifact expired: skipped without a word, and the executor is not asked.

<!-- trace: no-build -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
event skipped job=run:1:1 state=skipped reason="run 1 has no unexpired 9front-riscv64-* artifact"
```
<!-- end -->

### A newer run

A newer run of the same branch is found while an older one is still queued. The older job's check run is closed (`skipped`, "Not tested") after the newer is announced. A running job is never superseded: it is finished first.

<!-- trace: superseded -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:2:1 state=queued sha=def branch=main pr=0
gh ListCheckRuns sha=def
gh ListArtifacts run=2
gh DownloadArtifact artifact=102
exec Inspect artifact=9front-riscv64-def -> ok
gh CreateCheckRun external_id=run:2:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=2
event announced job=run:2:1 state=queued check_run=2
event superseded job=run:1:1 state=superseded reason="superseded by run:2:1"
gh UpdateCheckRun check_run=1 status=completed conclusion=skipped title="Not tested"
# step
event started job=run:2:1 state=running tries=0
exec Inspect artifact=9front-riscv64-def -> ok
gh UpdateCheckRun check_run=2 status=in_progress title="Testing"
exec Run job=run:2:1 artifact=9front-riscv64-def -> verdict=pass healthy=true
event finished job=run:2:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=2 status=completed conclusion=success title="Booted in 20s"
```
<!-- end -->

### A job GitHub already knows

GitHub already has a completed check run of this app for the job, as after the loss of the state file. The job is skipped and nothing more is asked of anyone.

<!-- trace: known -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
event known job=run:1:1 state=skipped check_run=50
# step
```
<!-- end -->

### The lab fails once

The test ends with the lab's failure, not the kernel's (`infra`, the test bed is healthy): the job is queued again, its check run says "Retrying", and the second test passes. After `MaxTries` (2) tests a lab failure would be reported as `neutral`, "Lab problem".

<!-- trace: lab-failure -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
# step
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=infra healthy=true
event warn retry job=run:1:1 state=queued tries=1 reason="U-Boot did not run this job's ci.scr"
gh UpdateCheckRun check_run=1 status=queued title="Retrying"
# step
event started job=run:1:1 state=running tries=1
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=run:1:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=1 status=completed conclusion=success title="Booted in 20s"
```
<!-- end -->

### A kernel that cannot be tested

A kernel that the executor cannot test (`Unusable`), as one that is not an image: it is the build's failure, so the check run completes with `failure` at once. The test bed is not used and no try is counted. `Inspect` refuses it when the job is announced too, but a job is skipped then only if there is nothing to test; this one has something, and it is the build's failure that someone must be told of, so it is announced and fails when its turn comes.

<!-- trace: unusable -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> refused kind=unusable
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
# step
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> refused kind=unusable
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
event finished job=run:1:1 state=done conclusion=failure title="Kernel unusable"
gh UpdateCheckRun check_run=1 status=completed conclusion=failure title="Kernel unusable"
```
<!-- end -->

### The test bed does not come back

A test after which the executor reports the test bed unhealthy, then a `Recover` that fails. The next job waits: `recovering` with `because=unhealthy`, `down` once, then silence for `BrokenDelay` (the next step, five minutes later, does nothing), then `recovering` again, now `because=down`; when `Recover` works, `up`, and the job starts.

<!-- trace: test-bed-down -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
event found job=run:2:1 state=queued sha=def branch=dev pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
gh ListCheckRuns sha=def
gh ListArtifacts run=2
gh DownloadArtifact artifact=102
exec Inspect artifact=9front-riscv64-def -> ok
gh CreateCheckRun external_id=run:2:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=2
event announced job=run:2:1 state=queued check_run=2
# step
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=pass healthy=false
event finished job=run:1:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=1 status=completed conclusion=success title="Booted in 20s"
# step
event recovering because=unhealthy
exec Recover -> down: no login
event error down why="no login"
# 5m0s later
# step
# 6m0s later
# step
event recovering because=down
exec Recover -> ok
event up
event started job=run:2:1 state=running tries=0
exec Inspect artifact=9front-riscv64-def -> ok
gh UpdateCheckRun check_run=2 status=in_progress title="Testing"
exec Run job=run:2:1 artifact=9front-riscv64-def -> verdict=pass healthy=true
event finished job=run:2:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=2 status=completed conclusion=success title="Booted in 20s"
```
<!-- end -->

### A restart in the middle of a test

The controller is stopped (SIGTERM, ctx cancelled) while the executor is running a test, and started again. The job is left `running` with the try counted. On start the controller logs `serving` with the number of pending jobs and `resumed` for the job, recovers the test bed (`because=restart`) before it touches it, and tests the job again.

<!-- trace: restart -->
```text
event serving interval=1m0s pending=0
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> error: context canceled
event stopped why="context canceled"
# restart
event serving interval=1m0s pending=1
event warn resumed job=run:1:1 state=running tries=1
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event recovering because=restart
exec Recover -> ok
event started job=run:1:1 state=running tries=1
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=run:1:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=1 status=completed conclusion=success title="Booted in 20s"
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
sleep 1m0s
event stopped why="context canceled"
```
<!-- end -->

### Too many interruptions

A job that the controller found running at its start after it had made `MaxTries` tests of it, each ended by a restart: it does not try again. The job ends `neutral`, "Test interrupted", and whatever keeps stopping the controller, or the test bed under the test, is what to look at.

<!-- trace: interrupted -->
```text
# restart
event serving interval=1m0s pending=1
event warn resumed job=run:1:1 state=running tries=2
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event warn interrupted job=run:1:1 state=running tries=2
event finished job=run:1:1 state=done conclusion=neutral title="Test interrupted"
gh UpdateCheckRun check_run=1 status=completed conclusion=neutral title="Test interrupted"
sleep 1m0s
event stopped why="context canceled"
```
<!-- end -->

### GitHub says wait

GitHub rate-limits the poll. The controller logs `poll-failed` and waits as long as GitHub says it must (7 minutes here) instead of the usual interval, then goes on as if nothing had happened.

<!-- trace: github-down -->
```text
event serving interval=1m0s pending=0
gh ListRuns workflow=kernel.yml -> error: github: GET /actions/runs: 403 Forbidden (rate limited, retry after 7m0s)
event warn poll-failed err="github: GET /actions/runs: 403 Forbidden (rate limited, retry after 7m0s)"
sleep 7m0s
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=run:1:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=1 status=completed conclusion=success title="Booted in 20s"
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
sleep 1m0s
event stopped why="context canceled"
```
<!-- end -->

### GitHub fails when a test starts

The job was announced, then GitHub is down (a 502) when the controller
polls and when it starts the test.  The poll fails (`poll-failed`), and
the step fails as it marks the check run in progress (`step-failed`),
before the executor is asked to `Run` anything.  The job stays `running`
with no try counted, and is started again, in the next round, from the
artifact the controller kept.

<!-- trace: github-fails-at-start -->
```text
event serving interval=1m0s pending=1
gh ListRuns workflow=kernel.yml -> error: 502 Bad Gateway
event warn poll-failed err="502 Bad Gateway"
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing" -> error: 502 Bad Gateway
event warn step-failed err="502 Bad Gateway"
sleep 1m0s
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=run:1:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=1 status=completed conclusion=success title="Booted in 20s"
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
sleep 1m0s
event stopped why="context canceled"
```
<!-- end -->

### GitHub fails at the end

GitHub fails when the controller reports the end of a test. The job is done (the state was saved first) and the verdict is logged as `unreported`, but it is not told again: the check run stays "in progress". This is a known gap; see below.

<!-- trace: unreported -->
```text
# poll
gh ListRuns workflow=kernel.yml
gh ListOpenPRs
gh ListIssueComments
event found job=run:1:1 state=queued sha=abc branch=main pr=0
gh ListCheckRuns sha=abc
gh ListArtifacts run=1
gh DownloadArtifact artifact=101
exec Inspect artifact=9front-riscv64-abc -> ok
gh CreateCheckRun external_id=run:1:1 status=queued title="Waiting for the BeagleV-Fire" -> check_run=1
event announced job=run:1:1 state=queued check_run=1
# step
event started job=run:1:1 state=running tries=0
exec Inspect artifact=9front-riscv64-abc -> ok
gh UpdateCheckRun check_run=1 status=in_progress title="Testing"
exec Run job=run:1:1 artifact=9front-riscv64-abc -> verdict=pass healthy=true
event finished job=run:1:1 state=done conclusion=success title="Booted in 20s"
gh UpdateCheckRun check_run=1 status=completed conclusion=success title="Booted in 20s" -> error: 502 Bad Gateway
event error unreported job=run:1:1 state=done err="502 Bad Gateway"
```
<!-- end -->

## Restarts and failures

A restart loses nothing.  The state file is written before GitHub is
told, and the check run of a job is named by its key, so what is done
twice, as a poll listing a run again, finds it done.  What can be lost is
the end of a job that GitHub fails to take (below).

| what fails | what happens | tried again |
|-|-|-|
| GitHub, listing in a poll | `poll-failed`; the poll's work ends there; pending jobs are still run | at the next poll, after the interval, or after as long as GitHub says if it rate-limits |
| GitHub, announcing a job | `poll-failed`; the job stays queued, without a check run | when the job starts, which creates the check run |
| GitHub, at the start of a test (the artifact, the check run) | `step-failed`; the job stays running, and no try is counted | the next step takes it again |
| GitHub, at the end of a test | `unreported`; the job is done, its check run stays `in_progress` | **no**: see below |
| GitHub, answering a retest request | `poll-failed`; the request is remembered | no |
| the state file cannot be saved | the error of the poll or step | at the next |
| `Inspect` fails with a plain error | the lab's failure: `infra`, a try | by `MaxTries` |
| `Run` fails with an error that is not `ctx`'s, or reports what does not `Validate` | `infra`, with the test bed in doubt: `recovering` before the next job | by `MaxTries` |
| the test bed does not come back | `down`, once; no test is run until `Recover` works | every `BrokenDelay` |
| the controller stops in a test | the job stays running; at the start `resumed`, and the test bed is recovered | up to `MaxTries` tests in all, then `interrupted` |

A job waits queued, with its check run saying so, for as long as the test
bed is down; new runs of its branch supersede it in the meantime.

### The gap: a verdict GitHub did not take

`finish` saves the job as done and then tells GitHub.  If GitHub fails
at that moment (`unreported`), the verdict is in the state file and in
the journal but never reaches the check run, which stays `in_progress`,
and a retest request, which asks again, is the way out.  The scenario
`unreported` shows it.  `TODO.md` has it too: the report should be kept
with the job, and sent until GitHub takes it.

## Keeping this true

The scenarios are in `service/internal/controller/lifecycle_test.go`;
`testdata/lifecycle.txt` has what each did when this was written.  `go
test ./internal/controller` fails when

- a scenario does something else than `testdata/lifecycle.txt` has,
- the trace of a scenario in this file is not the one the scenario
  makes, or this file has none for it,
- the table of events lacks an event of `Events()`, has one that is not,
  or has them in another order,
- a row of the table says another level, other attributes, or another
  state of the job after the event than the traces show,
- an event happens in no scenario.

When a change of the controller changes a trace on purpose,

    cd nix/service && go test ./internal/controller -run Lifecycle -update

rewrites `testdata/lifecycle.txt` and the traces here.  Read the diff: it
is the change to what the controller does, as a reviewer sees it.  A new
event takes a constant and a place in `Events()` and `level()` in
`event.go`, a row in the table above, and a scenario that makes it
happen.
