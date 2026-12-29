//go:build ios

package mywant

import (
	"context"
	"time"
)

// iOS: nothing kept, nothing sent; the calls in trace.go are OpenTelemetry's
// no-ops.

type OTELShutdownFunc func(context.Context) error

func InitOTEL(_ context.Context, _ string) (OTELShutdownFunc, error) {
	return func(context.Context) error { return nil }, nil
}

func TracingOn() bool     { return false }
func IsOTELEnabled() bool { return false }

func traceKeepsState(string) bool { return false }

type TraceFilter struct {
	Since, Until time.Time
	WantID       string
	Character    string
	Limit        int
}
type TraceSummary struct{}
type TraceDetail struct {
	TraceID string `json:"traceId"`
}

func ListTraces(TraceFilter) ([]TraceSummary, error) { return nil, nil }
func GetTrace(id string) (TraceDetail, error)        { return TraceDetail{TraceID: id}, nil }
func TraceFiles() []string                           { return nil }
