//go:build !ios

package mywant

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func flushTracing(t *testing.T) {
	t.Helper()
	if tp, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider); ok {
		_ = tp.ForceFlush(context.Background())
	}
	if lp, ok := otel.GetLoggerProvider().(*sdklog.LoggerProvider); ok {
		_ = lp.ForceFlush(context.Background())
	}
}

// A span and the logs in its trace are kept, found by the trace and by the
// want they are about.
func TestTraceKeptAndRead(t *testing.T) {
	dir := t.TempDir()
	stop, err := initTracing(context.Background(), dir, "", TraceSettings{On: true, Shard: "month", Flush: 50 * time.Millisecond, State: "answer"})
	if err != nil {
		t.Fatal(err)
	}
	defer stop(context.Background())

	ctx, sp := Span(context.Background(), "errand", Ref{ActorCharacter, "chr-1"}, Ref{ActorWant, "w-1"}, attribute.String(TextAttrPrefix+"asked", "再検索して"))
	Event(ctx, "errand.find", Ref{ActorCharacter, "chr-1"}, Ref{ActorWant, "w-1"})
	_, child := Span(ctx, "want.run", Ref{ActorWant, "w-1"}, Ref{})
	child.End()
	sp.End()
	Event(ContextFor("row", "notif-1"), "row.created", Ref{ActorWant, "w-2"}, Ref{Kind: "row", ID: "notif-1"})
	flushTracing(t)

	tid := sp.SpanContext().TraceID().String()
	d, err := GetTrace(tid)
	if err != nil || len(d.Spans) != 2 || len(d.Logs) != 1 || d.Logs[0].Event != "errand.find" {
		t.Fatalf("trace %+v %v", d, err)
	}
	if d.Spans[0].Name != "errand" || d.Spans[1].ParentID != d.Spans[0].SpanID || d.Spans[0].Attrs[AttrActorID] != "chr-1" {
		t.Fatalf("spans %+v", d.Spans)
	}
	list, _ := ListTraces(TraceFilter{WantID: "w-1"})
	if len(list) != 1 || list[0].TraceID != tid || list[0].Name != "errand" || list[0].Spans != 2 || list[0].Logs != 1 {
		t.Fatalf("by want %+v", list)
	}
	list, _ = ListTraces(TraceFilter{Character: "chr-1"})
	if len(list) != 1 {
		t.Fatalf("by character %+v", list)
	}
	if row := TraceFor("row", "notif-1").TraceID().String(); len(mustTrace(t, row).Logs) != 1 {
		t.Fatal("row trace not found by its id")
	}
	if fs := TraceFiles(); len(fs) != 1 || fs[0] != time.Now().Format("2006-01") {
		t.Fatalf("files %v", fs)
	}
}

func mustTrace(t *testing.T, id string) TraceDetail {
	d, err := GetTrace(id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A file a day when asked; files older than kept are removed.
func TestTraceShardsAndKeep(t *testing.T) {
	dir := t.TempDir()
	s := newTraceShards(dir, "day")
	if p := s.period(time.Date(2026, 12, 28, 10, 0, 0, 0, time.Local)); p != "2026-12-28" {
		t.Fatal(p)
	}
	for _, p := range []string{"2026-09-01", "2026-12-27", "2026-12-28"} {
		if _, err := s.db(p); err != nil {
			t.Fatal(err)
		}
	}
	gone := s.prune(30*24*time.Hour, time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local))
	if len(gone) != 1 || gone[0] != "2026-09-01" {
		t.Fatalf("gone %v", gone)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-09-01.db")); !os.IsNotExist(err) {
		t.Fatal("old file still there")
	}
	if len(s.periods()) != 2 || parseKeep("90d") != 90*24*time.Hour || parseKeep("0") != 0 || parseKeep("12h") != 12*time.Hour {
		t.Fatal("keep")
	}
	if s.prune(0, time.Now()) != nil {
		t.Fatal("keep 0 removes nothing")
	}
}

type fakeSpanExp struct {
	mu   sync.Mutex
	got  []sdktrace.ReadOnlySpan
	fail bool
}

func (f *fakeSpanExp) ExportSpans(_ context.Context, s []sdktrace.ReadOnlySpan) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return os.ErrDeadlineExceeded
	}
	f.got = append(f.got, s...)
	return nil
}
func (f *fakeSpanExp) Shutdown(context.Context) error { return nil }

type fakeLogExp struct {
	mu  sync.Mutex
	got []sdklog.Record
}

func (f *fakeLogExp) Export(_ context.Context, r []sdklog.Record) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range r {
		f.got = append(f.got, x.Clone())
	}
	return nil
}
func (f *fakeLogExp) Shutdown(context.Context) error   { return nil }
func (f *fakeLogExp) ForceFlush(context.Context) error { return nil }

// What is kept is sent on from where it was up to: nothing while the receiver
// fails, all of it once it answers, nothing twice; words said and a want's
// state (but its answer) stay home unless asked.
func TestTraceForwardedFromTheFiles(t *testing.T) {
	dir := t.TempDir()
	set := TraceSettings{On: true, Shard: "month", Flush: 20 * time.Millisecond, State: "answer"}
	stop, err := initTracing(context.Background(), dir, "", set)
	if err != nil {
		t.Fatal(err)
	}
	defer stop(context.Background())
	ctx, sp := Span(context.Background(), "notice.slot", Ref{ActorEngine, "slots"}, Ref{Kind: "slot", ID: "from:robot"}, attribute.String(TextAttrPrefix+"body", "秘密の件名"))
	Event(ctx, "row.read", Ref{ActorPerson, "dev-1"}, Ref{Kind: "row", ID: "r1"})
	Event(ContextFor(ActorWant, "w"), "want.state", Ref{ActorWant, "w"}, Ref{}, attribute.String("state.key", "progress"))
	Event(ContextFor(ActorWant, "w"), "want.state", Ref{ActorWant, "w"}, Ref{}, attribute.String("state.key", "say"))
	sp.End()
	flushTracing(t)

	spans, logs := &fakeSpanExp{fail: true}, &fakeLogExp{}
	res := sdkresource.NewSchemaless()
	f := &otlpForwarder{shards: currentShards(), res: res, set: set, spans: spans, logExp: logs, batch: 500}
	f.logs = sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(logs, sdklog.WithExportInterval(time.Hour))), sdklog.WithResource(res))
	f.pass(context.Background())
	if len(spans.got) != 0 || len(logs.got) != 0 {
		t.Fatal("sent while failing")
	}
	spans.fail = false
	f.pass(context.Background())
	f.pass(context.Background())
	if len(spans.got) != 1 || len(logs.got) != 2 {
		t.Fatalf("sent %d spans %d logs", len(spans.got), len(logs.got))
	}
	for _, kv := range spans.got[0].Attributes() {
		if string(kv.Key) == TextAttrPrefix+"body" {
			t.Fatal("words sent out")
		}
	}
	if spans.got[0].Resource() == nil || spans.got[0].SpanContext().TraceID() != sp.SpanContext().TraceID() {
		t.Fatal("span not as kept")
	}
	if !logs.got[0].TraceID().IsValid() {
		t.Fatal("log lost its trace")
	}
}
