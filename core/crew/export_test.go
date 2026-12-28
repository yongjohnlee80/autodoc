package crew

import (
	"context"
	"time"
)

// Owe and PayOwed expose the scheduler's owed ends to the external cells.
func (s *Scheduler) Owe(session, token string, o Outcome) { s.owe(session, token, owedEnd{outcome: o}) }

func (s *Scheduler) PayOwed(ctx context.Context) bool { return s.payOwed(ctx) }

// AttemptWith runs one attempt of a reserved wake as the scheduler's look does: it takes a permit
// and the wait group's count first, which the attempt gives back.
func (s *Scheduler) AttemptWith(ctx context.Context, session, token string, ep Endpoint) Outcome {
	s.permits <- struct{}{}
	s.wg.Add(1)
	return s.attemptWith(ctx, ctx, session, token, ep)
}

// SetRoots points the Claude waker at a test's own socket folders.
func (w *ClaudeWaker) SetRoots(roots ...string) { w.roots = roots }

// CheckLocator exposes the endpoint validation to the external cells.
func CheckLocator(kind, locator string, uid int) (string, error) {
	return checkLocator(kind, locator, uid)
}

// Classify exposes how a waker's error is classified.
func Classify(err error) Outcome { return classify(err) }

// SetRoots points the Codex waker at a test's own socket folders.
func (w *CodexWaker) SetRoots(roots ...string) { w.roots = roots }

// SetRoots points the OpenCode waker at a test's own socket folders.
func (w *OpenCodeWaker) SetRoots(roots ...string) { w.roots = roots }

// AliveReporters is how many sessions' prompt-reporter heartbeats m holds (ReporterAlive).
func AliveReporters(m *Manager) int {
	m.aliveMu.Lock()
	defer m.aliveMu.Unlock()
	return len(m.alive)
}

// KeptCauses is how many sessions' last wake-failure causes m holds (noteCause).
func KeptCauses(m *Manager) int {
	m.aliveMu.Lock()
	defer m.aliveMu.Unlock()
	return len(m.causes)
}

// SetCLIProbeTimeout bounds the runs of the probe that reads what a CLI takes (Codex's --no-daemon,
// OpenCode's --standalone) by d for the test's length.
func SetCLIProbeTimeout(t interface{ Cleanup(func()) }, d time.Duration) {
	was := cliProbeTimeout
	cliProbeTimeout = d
	t.Cleanup(func() { cliProbeTimeout = was })
}

// SetClaudeFindTimeouts bounds ClaudeOf's run of mise by first, and its run again after a timeout
// by retry, for the test's length.
func SetClaudeFindTimeouts(t interface{ Cleanup(func()) }, first, retry time.Duration) {
	f, r := claudeFindTimeout, claudeFindRetry
	claudeFindTimeout, claudeFindRetry = first, retry
	t.Cleanup(func() { claudeFindTimeout, claudeFindRetry = f, r })
}
