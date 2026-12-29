//go:build !ios

package mywant

// otel.go — OpenTelemetry set up: every span and log kept in SQLite first
// (trace_store.go), and sent on to a receiver run elsewhere when one is set.
//
// The receiver is OpenTelemetry's standard settings, read as they are:
//
//	OTEL_EXPORTER_OTLP_ENDPOINT   http://host:4317 (config's otel_endpoint is
//	                              the same; host:port alone is taken as http://)
//	OTEL_EXPORTER_OTLP_PROTOCOL   grpc (default) / http/protobuf
//	OTEL_EXPORTER_OTLP_HEADERS    Authorization=… (emptied in a backup)
//	OTEL_EXPORTER_OTLP_CERTIFICATE, _INSECURE, _TIMEOUT, _COMPRESSION
//	OTEL_SERVICE_NAME             mywant by default
//	OTEL_RESOURCE_ATTRIBUTES      added to every span and log
//	OTEL_TRACES_SAMPLER(_ARG)     all by default
//
// What is sent is read from the files (otlpForwarder): from where it was up
// to, so nothing is lost while the receiver is down, and a receiver set
// later is sent what came before.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	grpccodes "google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

// OTELShutdownFunc is returned by InitOTEL and must be called on server shutdown.
type OTELShutdownFunc func(context.Context) error

var tracingOn struct {
	sync.RWMutex
	on        bool
	keepState string
}

// traceKeepsState: a change of this state field is kept (KeepState).
func traceKeepsState(key string) bool {
	tracingOn.RLock()
	defer tracingOn.RUnlock()
	switch tracingOn.keepState {
	case "all":
		return true
	case "off":
		return false
	}
	return answerStateKeys[key]
}

// TracingOn: spans and logs are being kept.
func TracingOn() bool {
	tracingOn.RLock()
	defer tracingOn.RUnlock()
	return tracingOn.on
}

// IsOTELEnabled is TracingOn (its old name).
func IsOTELEnabled() bool { return TracingOn() }

// OTLPEndpoint is the receiver's address: endpoint (config's otel_endpoint),
// else OTEL_EXPORTER_OTLP_ENDPOINT; host:port taken as http://host:port.
func OTLPEndpoint(endpoint string) string {
	if endpoint == "" {
		endpoint = os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint != "" && !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	return endpoint
}

// InitOTEL keeps spans and logs in ~/.mywant/trace (unless MYWANT_TRACE=off)
// and, when a receiver is set (endpoint, or OTEL_EXPORTER_OTLP_ENDPOINT),
// sends them on.
func InitOTEL(ctx context.Context, endpoint string) (OTELShutdownFunc, error) {
	return initTracing(ctx, filepath.Join(MyWantHomeDir(), "trace"), endpoint, TraceSettingsFromEnv())
}

func traceResource(ctx context.Context) *sdkresource.Resource {
	base := sdkresource.NewSchemaless(semconv.ServiceName("mywant"))
	env, err := sdkresource.New(ctx, sdkresource.WithFromEnv(), sdkresource.WithHost())
	if err != nil || env == nil {
		return base
	}
	res, err := sdkresource.Merge(base, env)
	if err != nil {
		return base
	}
	return res
}

func initTracing(ctx context.Context, dir, endpoint string, set TraceSettings) (OTELShutdownFunc, error) {
	noop := func(context.Context) error { return nil }
	if !set.On {
		return noop, nil
	}
	shards := newTraceShards(dir, set.Shard)
	res := traceResource(ctx)

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(&sqliteSpanExporter{shards: shards}, sdktrace.WithBatchTimeout(set.Flush)),
		sdktrace.WithResource(res),
	)
	lp := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(&sqliteLogExporter{shards: shards}, sdklog.WithExportInterval(set.Flush))),
		sdklog.WithResource(res),
	)
	otel.SetTracerProvider(tp)
	otel.SetLoggerProvider(lp)

	traceRT.Lock()
	traceRT.shards, traceRT.settings = shards, set
	traceRT.Unlock()
	tracingOn.Lock()
	tracingOn.on, tracingOn.keepState = true, set.KeepState
	tracingOn.Unlock()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	// Old files go, as kept (MYWANT_TRACE_KEEP): now and every hour.
	if gone := shards.prune(set.Keep, time.Now()); len(gone) > 0 {
		InfoLog("[TRACE] removed %v", gone)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				shards.prune(set.Keep, time.Now())
			}
		}
	}()

	var fwd *otlpForwarder
	if ep := OTLPEndpoint(endpoint); ep != "" {
		f, err := newOTLPForwarder(ctx, ep, shards, res, set)
		if err != nil {
			ErrorLog("[TRACE] not sending to %s: %v", ep, err)
		} else {
			fwd = f
			wg.Add(1)
			go func() { defer wg.Done(); fwd.run(stop) }()
			InfoLog("[TRACE] keeping in %s, sending to %s", dir, ep)
		}
	}
	if fwd == nil {
		InfoLog("[TRACE] keeping in %s", dir)
	}

	return func(ctx context.Context) error {
		var errs []string
		if err := tp.Shutdown(ctx); err != nil {
			errs = append(errs, err.Error())
		}
		if err := lp.Shutdown(ctx); err != nil {
			errs = append(errs, err.Error())
		}
		close(stop)
		wg.Wait()
		if fwd != nil {
			fwd.pass(ctx) // what was written as it stopped
			fwd.shutdown(ctx)
		}
		tracingOn.Lock()
		tracingOn.on = false
		tracingOn.Unlock()
		traceRT.Lock()
		traceRT.shards = nil
		traceRT.Unlock()
		shards.close()
		if len(errs) > 0 {
			return fmt.Errorf("trace shutdown: %s", strings.Join(errs, "; "))
		}
		return nil
	}, nil
}

// ── Sending on: from the files to the receiver ──────────────────────────────

// otlpForwarder reads what was kept after its marks and sends it.
type otlpForwarder struct {
	shards *traceShards
	res    *sdkresource.Resource
	set    TraceSettings
	spans  sdktrace.SpanExporter
	logExp sdklog.Exporter
	logs   *sdklog.LoggerProvider
	// logsAsSpans: the receiver takes no logs (Jaeger): each is sent as a
	// span of no length under the span it happened in, so it still shows.
	logsAsSpans bool
	interval    time.Duration
	batch       int
}

// The mark names, per file.
const (
	markSpans = "otlp.spans"
	markLogs  = "otlp.logs"
)

func newOTLPForwarder(ctx context.Context, endpoint string, shards *traceShards, res *sdkresource.Resource, set TraceSettings) (*otlpForwarder, error) {
	// The exporters read the standard settings themselves (headers, TLS,
	// timeout, compression); the endpoint is given as read here.
	os.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
	f := &otlpForwarder{shards: shards, res: res, set: set, interval: 5 * time.Second, batch: 500}
	if f.set.Flush > f.interval {
		f.interval = f.set.Flush
	}
	switch p := strings.ToLower(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL")); p {
	case "", "grpc":
		se, err := otlptracegrpc.New(ctx)
		if err != nil {
			return nil, err
		}
		le, err := otlploggrpc.New(ctx)
		if err != nil {
			return nil, err
		}
		f.spans, f.logExp = se, le
	default:
		exp, err := newOTLPHTTP(ctx, p)
		if err != nil {
			return nil, err
		}
		f.spans, f.logExp = exp.spans, exp.logs
	}
	// Logs are sent through a provider of their own, so they carry the
	// resource (service.name) the receiver sorts by.
	f.logs = sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(f.logExp, sdklog.WithExportInterval(time.Hour), sdklog.WithMaxQueueSize(f.batch*4), sdklog.WithExportMaxBatchSize(f.batch))),
		sdklog.WithResource(res),
	)
	return f, nil
}

func (f *otlpForwarder) run(stop <-chan struct{}) {
	tick := time.NewTicker(f.interval)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			f.pass(context.Background())
		}
	}
}

// pass sends what each file holds past its marks, oldest file first; it
// stops at the first failure, to try again next time from there.
func (f *otlpForwarder) pass(ctx context.Context) {
	for _, p := range f.shards.periods() {
		d, err := f.shards.db(p)
		if err != nil {
			continue
		}
		for {
			n, err := f.sendSpans(ctx, d)
			if err != nil {
				ErrorLog("[TRACE] sending spans of %s: %v", p, err)
				return
			}
			if n < f.batch {
				break
			}
		}
		for {
			n, err := f.sendLogs(ctx, d)
			if err != nil {
				ErrorLog("[TRACE] sending logs of %s: %v", p, err)
				return
			}
			if n < f.batch {
				break
			}
		}
	}
}

func mark(d *sql.DB, name string) int64 {
	var n int64
	_ = d.QueryRow(`SELECT n FROM marks WHERE name = ?`, name).Scan(&n)
	return n
}

func setMark(d *sql.DB, name string, n int64) error {
	_, err := d.Exec(`INSERT INTO marks(name, n) VALUES(?, ?) ON CONFLICT(name) DO UPDATE SET n = excluded.n`, name, n)
	return err
}

// outAttrs is what of a span's or log's attributes goes out: words said only
// when MYWANT_OTEL_TEXT=on.
func (f *otlpForwarder) outAttrs(kvs []attribute.KeyValue) []attribute.KeyValue {
	if f.set.Text {
		return kvs
	}
	out := kvs[:0]
	for _, kv := range kvs {
		if !strings.HasPrefix(string(kv.Key), TextAttrPrefix) {
			out = append(out, kv)
		}
	}
	return out
}

func (f *otlpForwarder) sendSpans(ctx context.Context, d *sql.DB) (int, error) {
	from := mark(d, markSpans)
	rows, err := d.Query(`SELECT rowid, trace_id, span_id, parent_id, name, kind, start_ns, end_ns, status, status_msg, attrs, links, events
FROM spans WHERE rowid > ? ORDER BY rowid LIMIT ?`, from, f.batch)
	if err != nil {
		return 0, err
	}
	var stubs tracetest.SpanStubs
	last := from
	for rows.Next() {
		var rowid, a, b int64
		var kind, status int
		var tid, sid string
		var parent, name, msg, attrs, links, events sql.NullString
		if err := rows.Scan(&rowid, &tid, &sid, &parent, &name, &kind, &a, &b, &status, &msg, &attrs, &links, &events); err != nil {
			continue
		}
		last = rowid
		st := tracetest.SpanStub{
			Name:                 name.String,
			SpanContext:          trace.NewSpanContext(trace.SpanContextConfig{TraceID: parseTraceID(tid), SpanID: parseSpanID(sid), TraceFlags: trace.FlagsSampled}),
			SpanKind:             trace.SpanKind(kind),
			StartTime:            time.Unix(0, a),
			EndTime:              time.Unix(0, b),
			Attributes:           f.outAttrs(decodeAttrs(attrs.String)),
			Status:               sdktrace.Status{Code: codes.Code(status), Description: msg.String},
			Resource:             f.res,
			InstrumentationScope: instrumentation.Scope{Name: traceScope},
		}
		if parent.String != "" {
			st.Parent = trace.NewSpanContext(trace.SpanContextConfig{TraceID: parseTraceID(tid), SpanID: parseSpanID(parent.String), TraceFlags: trace.FlagsSampled})
		}
		var kl []keptLink
		_ = jsonUnmarshal(links.String, &kl)
		for _, l := range kl {
			st.Links = append(st.Links, sdktrace.Link{SpanContext: trace.NewSpanContext(trace.SpanContextConfig{TraceID: parseTraceID(l.Trace), SpanID: parseSpanID(l.Span), TraceFlags: trace.FlagsSampled})})
		}
		var ke []keptEvent
		_ = jsonUnmarshal(events.String, &ke)
		for _, e := range ke {
			st.Events = append(st.Events, sdktrace.Event{Name: e.Name, Time: time.Unix(0, e.At), Attributes: f.outAttrs(decodeAttrs(e.Attrs))})
		}
		stubs = append(stubs, st)
	}
	rows.Close()
	if len(stubs) == 0 {
		return 0, nil
	}
	if err := f.spans.ExportSpans(ctx, stubs.Snapshots()); err != nil {
		return 0, err
	}
	return len(stubs), setMark(d, markSpans, last)
}

// stateSent: a want's state change goes out (MYWANT_OTEL_STATE): all, or
// only its answer.
func (f *otlpForwarder) stateSent(event string, attrs []attribute.KeyValue) bool {
	if event != "want.state" || f.set.State == "all" {
		return true
	}
	for _, kv := range attrs {
		if string(kv.Key) == "state.key" {
			return answerStateKeys[kv.Value.AsString()]
		}
	}
	return false
}

// answerStateKeys: the state fields a want's answer is in.
var answerStateKeys = map[string]bool{"say": true, "answer": true, "final_result": true, "result": true}

func (f *otlpForwarder) sendLogs(ctx context.Context, d *sql.DB) (int, error) {
	from := mark(d, markLogs)
	rows, err := d.Query(`SELECT rowid, trace_id, span_id, at_ns, severity, body, event, attrs FROM logs WHERE rowid > ? ORDER BY rowid LIMIT ?`, from, f.batch)
	if err != nil {
		return 0, err
	}
	type kept struct {
		tid, sid, body, event string
		rowid, at             int64
		sev                   int
		attrs                 []attribute.KeyValue
	}
	var list []kept
	last := from
	n := 0
	for rows.Next() {
		var rowid, at int64
		var sev int
		var tid, sid, body, event, attrs sql.NullString
		if err := rows.Scan(&rowid, &tid, &sid, &at, &sev, &body, &event, &attrs); err != nil {
			continue
		}
		last, n = rowid, n+1
		kv := decodeAttrs(attrs.String)
		if !f.stateSent(event.String, kv) {
			continue
		}
		list = append(list, kept{tid.String, sid.String, body.String, event.String, rowid, at, sev, f.outAttrs(kv)})
	}
	rows.Close()
	if n == 0 {
		return 0, nil
	}
	asSpans := func() error {
		var stubs tracetest.SpanStubs
		for _, k := range list {
			tid := parseTraceID(k.tid)
			if !tid.IsValid() {
				continue
			}
			h := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", k.tid, k.rowid)))
			var sid trace.SpanID
			copy(sid[:], h[:8])
			name := k.event
			if name == "" {
				name = "log"
			}
			st := tracetest.SpanStub{
				Name:                 name,
				SpanContext:          trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled}),
				StartTime:            time.Unix(0, k.at),
				EndTime:              time.Unix(0, k.at),
				Attributes:           append(append([]attribute.KeyValue(nil), k.attrs...), attribute.Bool("mywant.log", true)),
				Resource:             f.res,
				InstrumentationScope: instrumentation.Scope{Name: traceScope},
			}
			if p := parseSpanID(k.sid); p.IsValid() {
				st.Parent = trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: p, TraceFlags: trace.FlagsSampled})
			}
			stubs = append(stubs, st)
		}
		if len(stubs) == 0 {
			return nil
		}
		return f.spans.ExportSpans(ctx, stubs.Snapshots())
	}
	if f.logsAsSpans {
		if err := asSpans(); err != nil {
			return 0, err
		}
		return n, setMark(d, markLogs, last)
	}
	logger := f.logs.Logger(traceScope)
	for _, k := range list {
		c := context.Background()
		if tid := parseTraceID(k.tid); tid.IsValid() {
			sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: parseSpanID(k.sid), TraceFlags: trace.FlagsSampled, Remote: true})
			c = trace.ContextWithRemoteSpanContext(c, sc)
		}
		var r otellog.Record
		r.SetTimestamp(time.Unix(0, k.at))
		r.SetSeverity(otellog.Severity(k.sev))
		r.SetBody(attribute.StringValue(k.body))
		r.SetEventName(k.event)
		r.AddAttributes(k.attrs...)
		logger.Emit(c, r)
	}
	if err := f.logs.ForceFlush(ctx); err != nil {
		if status.Code(err) != grpccodes.Unimplemented && !strings.Contains(err.Error(), "Unimplemented") {
			return 0, err
		}
		InfoLog("[TRACE] the receiver takes no logs: sending them as spans of no length")
		f.logsAsSpans = true
		if err := asSpans(); err != nil {
			return 0, err
		}
	}
	return n, setMark(d, markLogs, last)
}

func (f *otlpForwarder) shutdown(ctx context.Context) {
	_ = f.spans.Shutdown(ctx)
	_ = f.logs.Shutdown(ctx)
}
