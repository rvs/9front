package controller

import "log/slog"

// An Event is a step in the life of a job, or of the controller, and
// the message of the log record that marks it.  Each is logged once, at
// the moment the step is done, with the attributes job (the key) and
// state (the job's state after the step) if it concerns a job, and then
// its own.  nix/LIFECYCLE.md says when each happens and what comes with
// it, and lifecycle_test.go keeps it true.
type Event string

// Of a job, in the order of its life.
const (
	EvFound          Event = "found"           // a run or a retest request is worth a test: queued
	EvRefused        Event = "refused"         // a retest request that cannot be served: answered
	EvKnown          Event = "known"           // GitHub has a check run of the job already: skipped
	EvAnnounced      Event = "announced"       // its check run is created, queued
	EvSkipped        Event = "skipped"         // nothing to test: skipped
	EvSuperseded     Event = "superseded"      // a newer job of its group came first: its check run is closed
	EvStarted        Event = "started"         // a test of it begins: running
	EvRetry          Event = "retry"           // the lab failed: queued again
	EvInterrupted    Event = "interrupted"     // restarts ended too many of its tests: given up
	EvFinished       Event = "finished"        // its verdict is final: done
	EvUnreported     Event = "unreported"      // GitHub did not take the report
	EvReactionFailed Event = "reaction-failed" // a reaction to a retest request did not go through
)

// Of the controller and the test bed.
const (
	EvServing    Event = "serving"     // the controller runs
	EvResumed    Event = "resumed"     // it started and a job was running: the test bed is suspect
	EvRecovering Event = "recovering"  // the test bed is being brought back
	EvDown       Event = "down"        // it could not be: no test until it can
	EvUp         Event = "up"          // it could be, after being down
	EvPollFailed Event = "poll-failed" // a poll did not complete
	EvStepFailed Event = "step-failed" // a job's step did not complete
	EvStopped    Event = "stopped"     // the controller's context ended
)

func (e Event) level() slog.Level {
	switch e {
	case EvRetry, EvInterrupted, EvReactionFailed, EvResumed, EvPollFailed, EvStepFailed:
		return slog.LevelWarn
	case EvUnreported, EvDown:
		return slog.LevelError
	}
	return slog.LevelInfo
}

// Events are all of them, in the order of the lists above.
func Events() []Event {
	return []Event{
		EvFound, EvRefused, EvKnown, EvAnnounced, EvSkipped, EvSuperseded, EvStarted, EvRetry, EvInterrupted,
		EvFinished, EvUnreported, EvReactionFailed,
		EvServing, EvResumed, EvRecovering, EvDown, EvUp, EvPollFailed, EvStepFailed, EvStopped,
	}
}
