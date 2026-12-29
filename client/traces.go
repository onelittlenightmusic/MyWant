package client

import (
	"net/url"
	"strconv"
	"time"
)

// TraceQuery is what GET /api/v1/traces is asked.
type TraceQuery struct {
	Since, Until, Want, Character string
	Limit                         int
}

// TraceSummary is one trace listed.
type TraceSummary struct {
	TraceID    string    `json:"traceId" yaml:"traceId"`
	Start      time.Time `json:"start" yaml:"start"`
	End        time.Time `json:"end" yaml:"end"`
	Name       string    `json:"name" yaml:"name"`
	Spans      int       `json:"spans" yaml:"spans"`
	Logs       int       `json:"logs" yaml:"logs"`
	Wants      []string  `json:"wants,omitempty" yaml:"wants,omitempty"`
	Characters []string  `json:"characters,omitempty" yaml:"characters,omitempty"`
}

// TraceSpan is a span of a trace.
type TraceSpan struct {
	SpanID   string         `json:"spanId" yaml:"spanId"`
	ParentID string         `json:"parentId,omitempty" yaml:"parentId,omitempty"`
	Name     string         `json:"name" yaml:"name"`
	Start    time.Time      `json:"start" yaml:"start"`
	End      time.Time      `json:"end" yaml:"end"`
	Millis   float64        `json:"ms" yaml:"ms"`
	Status   int            `json:"status,omitempty" yaml:"status,omitempty"`
	Error    string         `json:"error,omitempty" yaml:"error,omitempty"`
	Attrs    map[string]any `json:"attrs,omitempty" yaml:"attrs,omitempty"`
	Links    []any          `json:"links,omitempty" yaml:"links,omitempty"`
}

// TraceLog is a log of a trace.
type TraceLog struct {
	SpanID string         `json:"spanId,omitempty" yaml:"spanId,omitempty"`
	At     time.Time      `json:"at" yaml:"at"`
	Event  string         `json:"event,omitempty" yaml:"event,omitempty"`
	Body   string         `json:"body" yaml:"body"`
	Attrs  map[string]any `json:"attrs,omitempty" yaml:"attrs,omitempty"`
}

// TraceDetail is a trace read whole.
type TraceDetail struct {
	TraceID string      `json:"traceId" yaml:"traceId"`
	Spans   []TraceSpan `json:"spans" yaml:"spans"`
	Logs    []TraceLog  `json:"logs" yaml:"logs"`
}

// ListTraces is GET /api/v1/traces; on: whether the server keeps them.
func (c *Client) ListTraces(q TraceQuery) ([]TraceSummary, bool, error) {
	v := url.Values{}
	for k, s := range map[string]string{"since": q.Since, "until": q.Until, "want": q.Want, "character": q.Character} {
		if s != "" {
			v.Set(k, s)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	path := "/api/v1/traces"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out struct {
		Traces []TraceSummary `json:"traces"`
		On     bool           `json:"on"`
	}
	err := c.Request("GET", path, nil, &out)
	return out.Traces, out.On, err
}

// GetTrace is GET /api/v1/traces/{id} (a trace id or a traceparent).
func (c *Client) GetTrace(id string) (*TraceDetail, error) {
	var out TraceDetail
	if err := c.Request("GET", "/api/v1/traces/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
