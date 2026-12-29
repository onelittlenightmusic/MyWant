//go:build !ios

package mywant

import (
	"context"
	"encoding/json"
	"fmt"

	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type otlpHTTPExporters struct {
	spans sdktrace.SpanExporter
	logs  sdklog.Exporter
}

// newOTLPHTTP: OTLP over HTTP (OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf).
// Its exporters (otlptracehttp, otlploghttp) are not in this build yet.
func newOTLPHTTP(_ context.Context, protocol string) (*otlpHTTPExporters, error) {
	return nil, fmt.Errorf("OTEL_EXPORTER_OTLP_PROTOCOL=%s: only grpc is built in for now", protocol)
}

func jsonUnmarshal(s string, v any) error {
	if s == "" {
		return nil
	}
	return json.Unmarshal([]byte(s), v)
}
