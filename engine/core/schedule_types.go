package mywant

import (
	"strings"
	"time"

	want_spec "github.com/onelittlenightmusic/want-spec"
)

// WhenSpec defines a scheduled execution time for a Want
type WhenSpec = want_spec.WhenSpec

// ParsedSchedule represents a parsed and processed schedule
type ParsedSchedule struct {
	Time          time.Time     // Next execution time
	Interval      time.Duration // Time between executions
	IsAbsolute    bool          // Whether this is a fixed time (at) vs relative interval (every)
	OriginalAt    string        // Original 'at' expression
	OriginalEvery string        // Original 'every' expression
}

// A want's own wake: Progress run once more at a time it names — WakeAt(t) ({"_wake_at"}), or any
// write of its wake_at field (kept through restarts; zero takes it back). The scheduler restarts it
// then and drops it; one already passed is taken back on restart.

// WakeAtState is the state field a want's wake is kept in (RFC3339).
const WakeAtState = "wake_at"

// wakeGrace is how late a wake is still done: one that came while the server
// was down is done when it is back, unless it is older than this — a moment
// that long gone is not worth waking for.
const wakeGrace = 10 * time.Minute

// WakeAt asks for Progress to run again at t, once.
func (n *Want) WakeAt(t time.Time) {
	if t.IsZero() {
		n.StoreState(WakeAtState, "")
		return
	}
	n.StoreState(WakeAtState, t.Format(wakeAtLayout))
}

// wakeAtLayout keeps a wake to the millisecond: a second's wait is a second,
// not up to two (RFC3339 parses it back).
const wakeAtLayout = "2006-01-02T15:04:05.000Z07:00"

// WaitLabel is the label that has a want wait before it takes in a change
// to what it imports ("1s", "500ms": a Go duration): its monitor is woken
// that long after the change, by the scheduler, instead of at once. On the
// want, not in its type, and the same for every type: how fast a chain
// steps on the board is the board's to say, not each want's work.
const WaitLabel = "mywant.io/wait"

// waitBeforeWake is the want's wait (WaitLabel); 0 for none or one that does
// not read as a duration.
func (n *Want) waitBeforeWake() time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(n.GetLabel(WaitLabel)))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// wakeBy asks to be woken by t: a wake already asked for, sooner, stands
// (changes coming close together are taken in together, the first wait
// not put off by the next).
func (n *Want) wakeBy(t time.Time) {
	if had, ok := wakeOf(n); ok && !had.After(t) && had.After(time.Now()) {
		return
	}
	n.WakeAt(t)
}

// wakeOf is the want's wake, if it has one.
func wakeOf(n *Want) (time.Time, bool) {
	v, _ := n.State.Load(WakeAtState)
	return parseWake(v)
}

// parseWake reads a wake_at value: ok is false for none.
func parseWake(v any) (time.Time, bool) {
	s, _ := v.(string)
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}
