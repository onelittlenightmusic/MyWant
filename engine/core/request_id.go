package mywant

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
)

// A config change's request ID (a counter, from server start), on the API log line of each want
// PUT/PATCH and on the restart and cancelled call it causes ("by q1a7").
var requestSeq atomic.Uint64

// NewRequestID is the next ID, starting with prefix.
func NewRequestID(prefix string) string {
	return prefix + strconv.FormatUint(requestSeq.Add(1), 36)
}

// SetChangeBy records the request this config came in with, for the restart
// it causes to name (applyWantChanges).
func (n *Want) SetChangeBy(requestID string) { n.changeBy = requestID }

// ChangeBy is the request SetChangeBy recorded, or "".
func (n *Want) ChangeBy() string { return n.changeBy }

// noteStop records why the want's agents are about to be stopped, for a call
// that stop cuts short to say (StopReason). A restart takes the request it was
// for (RestartWantBy), once.
func (n *Want) noteStop(reason string) {
	if reason == "restart" {
		if by := n.restartBy.Swap(nil); by != nil {
			reason = "restart by " + *by
		}
	}
	n.stopReason.Store(&reason)
}

// StopReason is why the want's agents were last stopped, or "".
func (n *Want) StopReason() string {
	if r := n.stopReason.Load(); r != nil {
		return *r
	}
	return ""
}

// callFailure is the "failed" line's tail for a call: the error, and when the
// want stopping cut it short, why it stopped.
func callFailure(want *Want, err error) string {
	if errors.Is(err, context.Canceled) {
		if r := want.StopReason(); r != "" {
			return err.Error() + " (" + r + ")"
		}
	}
	return err.Error()
}
