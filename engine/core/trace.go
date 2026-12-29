package mywant

// trace.go — the engine's traces and logs, as everything else writes them.
//
// What happens is kept first, in SQLite (trace_store.go): a span for a thing
// done that takes time (an HTTP request, a mind's turn, an agent's run, a
// notice handed out), a log for a moment (a row of the notifications log
// written, a want's status changed). OpenTelemetry carries them; out to a
// receiver run elsewhere only when one is set (otel.go). Here only the API:
// nothing set (iOS, tracing off), every call is OpenTelemetry's no-op.
//
// Every span and log says who did it (actor) and to what (target) — a want, a
// character, the robot, a person (a device), the outside, the engine itself —
// so a receiver, or `mywant traces`, lists them by either.
//
// A thing that lives on — a want, a row of the notifications log — has a trace
// of its own, its id worked out from its own (TraceFor): what happens to it
// later joins the same trace with nothing kept to find it.

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const traceScope = "mywant"

// Who did a thing, or to what: kind and id.
type Ref struct {
	Kind string // want, character, robot, person, outside, engine, row, slot, thing
	ID   string
}

// The kinds of actor.
const (
	ActorWant      = "want"
	ActorCharacter = "character"
	ActorRobot     = "robot"
	ActorPerson    = "person"
	ActorOutside   = "outside"
	ActorEngine    = "engine"
)

// Attribute keys every span and log may carry. A key under "text." holds
// words said (a notice's, a question's): kept here, sent out only when
// MYWANT_OTEL_TEXT=on.
const (
	AttrActorKind  = "actor.kind"
	AttrActorID    = "actor.id"
	AttrTargetKind = "target.kind"
	AttrTargetID   = "target.id"
	AttrWantID     = "want.id"
	AttrWantType   = "want.type"
	AttrCharacter  = "character"
	AttrEvent      = "event"
	TextAttrPrefix = "text."
)

var propagator = propagation.TraceContext{}

// Span starts a span: name, who does it, to what. End it.
func Span(ctx context.Context, name string, actor, target Ref, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	return otel.Tracer(traceScope).Start(ctx, name, trace.WithAttributes(refAttrs(actor, target, attrs)...))
}

// SpanLinked is Span in a trace of its own, linked to where it came from
// (links: traceparents) — what is started by one thing and lives beyond it.
func SpanLinked(name string, actor, target Ref, links []string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	opts := []trace.SpanStartOption{trace.WithNewRoot(), trace.WithAttributes(refAttrs(actor, target, attrs)...)}
	for _, tp := range links {
		if sc := SpanContextOf(tp); sc.IsValid() {
			opts = append(opts, trace.WithLinks(trace.Link{SpanContext: sc}))
		}
	}
	return otel.Tracer(traceScope).Start(context.Background(), name, opts...)
}

// SpanIn is Span in ctx's trace, linked to other traces too (links:
// traceparents) — what belongs to one trace and was made by another.
func SpanIn(ctx context.Context, name string, actor, target Ref, links []string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts := []trace.SpanStartOption{trace.WithAttributes(refAttrs(actor, target, attrs)...)}
	for _, tp := range links {
		if sc := SpanContextOf(tp); sc.IsValid() {
			opts = append(opts, trace.WithLinks(trace.Link{SpanContext: sc}))
		}
	}
	return otel.Tracer(traceScope).Start(ctx, name, opts...)
}

// AnswerContext is a context in the trace of a want's answer (its result
// history entry's id): where it came, where it was said, and what was told of
// it later — a character come to tell it — worked out from the id alone.
func AnswerContext(id string) context.Context { return ContextFor("output", id) }

func refAttrs(actor, target Ref, attrs []attribute.KeyValue) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(attrs)+4)
	if actor.Kind != "" {
		out = append(out, attribute.String(AttrActorKind, actor.Kind), attribute.String(AttrActorID, actor.ID))
	}
	if target.Kind != "" {
		out = append(out, attribute.String(AttrTargetKind, target.Kind), attribute.String(AttrTargetID, target.ID))
	}
	return append(out, attrs...)
}

// Event logs a moment in ctx's trace: name, who, to what.
func Event(ctx context.Context, name string, actor, target Ref, attrs ...attribute.KeyValue) {
	if ctx == nil {
		ctx = context.Background()
	}
	var r otellog.Record
	r.SetTimestamp(time.Now())
	r.SetSeverity(otellog.SeverityInfo)
	r.SetBody(attribute.StringValue(name))
	r.SetEventName(name)
	r.AddAttributes(refAttrs(actor, target, attrs)...)
	r.AddAttributes(attribute.String(AttrEvent, name))
	otel.GetLoggerProvider().Logger(traceScope).Emit(ctx, r)
}

// TraceFor is the trace of a thing that lives on — a want, a row — its ids
// worked out from kind and id: the same every time, nothing kept.
func TraceFor(kind, id string) trace.SpanContext {
	h := sha256.Sum256([]byte(kind + ":" + id))
	var tid trace.TraceID
	var sid trace.SpanID
	copy(tid[:], h[:16])
	copy(sid[:], h[16:24])
	return trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, Remote: true})
}

// ContextFor is a context in the thing's own trace.
func ContextFor(kind, id string) context.Context {
	return trace.ContextWithRemoteSpanContext(context.Background(), TraceFor(kind, id))
}

// Traceparent is ctx's span as W3C traceparent ("" when none).
func Traceparent(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	c := propagation.MapCarrier{}
	propagator.Inject(ctx, c)
	return c["traceparent"]
}

// SpanContextOf reads a traceparent.
func SpanContextOf(tp string) trace.SpanContext {
	if tp == "" {
		return trace.SpanContext{}
	}
	ctx := propagator.Extract(context.Background(), propagation.MapCarrier{"traceparent": tp})
	return trace.SpanContextFromContext(ctx)
}

// ContextOf is a context continuing a traceparent (background when none).
func ContextOf(tp string) context.Context {
	if sc := SpanContextOf(tp); sc.IsValid() {
		return trace.ContextWithRemoteSpanContext(context.Background(), sc)
	}
	return context.Background()
}

// InjectHTTP puts ctx's span on an outgoing request's headers.
func InjectHTTP(ctx context.Context, h http.Header) {
	if ctx != nil {
		propagator.Inject(ctx, propagation.HeaderCarrier(h))
	}
}

// ExtractHTTP is a context continuing an incoming request's traceparent.
func ExtractHTTP(ctx context.Context, h http.Header) context.Context {
	return propagator.Extract(ctx, propagation.HeaderCarrier(h))
}

// TraceEnv is the environment a process started in ctx's span is given:
// TRACEPARENT (OpenTelemetry's name for it in the environment).
func TraceEnv(ctx context.Context) []string {
	if tp := Traceparent(ctx); tp != "" {
		return []string{"TRACEPARENT=" + tp}
	}
	return nil
}

// WithTraceEnv is env with TRACEPARENT set to ctx's span (env nil: this
// process's environment).
func WithTraceEnv(ctx context.Context, env []string) []string {
	add := TraceEnv(ctx)
	if len(add) == 0 {
		return env
	}
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, "TRACEPARENT=") {
			out = append(out, e)
		}
	}
	return append(out, add...)
}

// EndSpan ends a span, an error marking it failed.
func EndSpan(sp trace.Span, err error) {
	if err != nil {
		sp.RecordError(err)
		sp.SetStatus(2, err.Error()) // codes.Error
	}
	sp.End()
}

// ── A want's own trace ──────────────────────────────────────────────────────
// A want lives on for days; its status changing, what it logs and its state
// changing are logs in its own trace (TraceFor("want", id)), not one span
// held open until it ends — a want watching (most of them) never ends, and a
// span is sent only when it does.

func (n *Want) wantRefs() (Ref, []attribute.KeyValue) {
	return Ref{Kind: ActorWant, ID: n.Metadata.ID}, []attribute.KeyValue{
		attribute.String(AttrWantID, n.Metadata.ID),
		attribute.String(AttrWantType, n.Metadata.Type),
		attribute.String("want.name", n.Metadata.Name),
	}
}

func (n *Want) otelOnStatusChange(oldStatus, newStatus WantStatus) {
	if !TracingOn() {
		return
	}
	who, attrs := n.wantRefs()
	attrs = append(attrs, attribute.String("want.status.old", string(oldStatus)), attribute.String("want.status.new", string(newStatus)))
	Event(ContextFor(ActorWant, n.Metadata.ID), "want.status", who, Ref{}, attrs...)
}

// tracedLogs: each want's last log line kept.
var tracedLogs sync.Map

func (n *Want) otelEmitWantInfo(body string) {
	if !TracingOn() {
		return
	}
	// The same line again (a monitor's every tick) is not kept again.
	if prev, loaded := tracedLogs.Swap(n.Metadata.ID, body); loaded && prev.(string) == body {
		return
	}
	who, attrs := n.wantRefs()
	attrs = append(attrs, attribute.String(TextAttrPrefix+"log", body), attribute.String("want.status", string(n.Status)))
	Event(ContextFor(ActorWant, n.Metadata.ID), "want.log", who, Ref{}, attrs...)
}

// otelEmitStateChange: a state field changed (only on change: the history
// calls it for an entry written).
func (n *Want) otelEmitStateChange(key string, value any) {
	if !TracingOn() || !traceKeepsState(key) {
		return
	}
	val := fmt.Sprintf("%v", value)
	if len(val) > 512 {
		val = val[:512] + "…"
	}
	who, attrs := n.wantRefs()
	attrs = append(attrs, attribute.String("state.key", key), attribute.String(TextAttrPrefix+"state.value", val))
	Event(ContextFor(ActorWant, n.Metadata.ID), "want.state", who, Ref{}, attrs...)
}
