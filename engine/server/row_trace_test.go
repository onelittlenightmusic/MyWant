package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"go.opentelemetry.io/otel"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	mywant "mywant/engine/core"
)

func traceTestServer(t *testing.T) *Server {
	t.Helper()
	s := askTestServer(t)
	s.notifications.OnChange(s.noticeChanged)
	t.Cleanup(func() { s.notifications.OnChange(nil) })
	t.Setenv("MYWANT_TRACE_FLUSH", "10ms")
	stop, err := mywant.InitOTEL(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stop(context.Background()) })
	return s
}

func flushTraces() {
	if tp, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider); ok {
		_ = tp.ForceFlush(context.Background())
	}
	if lp, ok := otel.GetLoggerProvider().(*sdklog.LoggerProvider); ok {
		_ = lp.ForceFlush(context.Background())
	}
}

func rowOf(id string) NotificationEntry {
	for _, e := range noticeStore().allRows() {
		if e.ID == id {
			return e
		}
	}
	return NotificationEntry{}
}

// A question a want asks of what it heard is in the trace of the murmur
// heard, joined to it and its speaker, and to the want its answer changed;
// read on a device, the row keeps who read it, and the trace says so.
func TestAskInTheTraceOfWhatWasHeard(t *testing.T) {
	s := traceTestServer(t)
	speaker := inquiryTestWant(t, s, "speaker", nil, nil)
	asker := inquiryTestWant(t, s, "asker", nil, nil)

	// The speaker's murmur, born in a trace of its saying.
	said, sp := mywant.Span(context.Background(), "want.said", mywant.Ref{Kind: mywant.ActorWant, ID: speaker.Metadata.ID}, mywant.Ref{})
	bornIn("m-1", mywant.Traceparent(said))
	noteNotice(noticeRecord{ID: "m-1", WantID: speaker.Metadata.ID, Want: "speaker", Text: "雨になる", Hearers: []string{"me"}, Trace: mywant.Traceparent(said)})
	sp.End()
	m := rowOf("m-1")
	if m.Trace != mywant.Traceparent(said) {
		t.Fatalf("murmur row trace %q", m.Trace)
	}

	heard := &mywant.HeardMurmur{MurmurID: "m-1", FromID: speaker.Metadata.ID, FromName: "speaker"}
	s.askPersonHeard(asker, "speaker から聞いたこと", []mywant.Proposal{{ID: "shop", Ask: "傘を足す？",
		Choices: []mywant.ProposalChoice{appendTo("傘")}}}, heard)
	id := s.currentAsk().ID
	if _, ok := s.askReply("傘"); !ok {
		t.Fatal("not answered")
	}
	e := askRowOf(t, id)
	tid := mywant.SpanContextOf(m.Trace).TraceID()
	if mywant.SpanContextOf(e.Trace).TraceID() != tid {
		t.Fatalf("ask in another trace: %q vs %q", e.Trace, m.Trace)
	}
	want := map[string]string{relHeardFrom: "m-1", relSaidBy: speaker.Metadata.ID, relChanged: asker.Metadata.ID}
	for rel, id := range want {
		found := false
		for _, l := range e.Links {
			if l.Rel == rel && l.ID == id {
				found = true
			}
		}
		if !found {
			t.Fatalf("no %s %s in %+v", rel, id, e.Links)
		}
	}

	r := mux.SetURLVars(httptest.NewRequest("POST", "/api/v1/notices/m-1/read", strings.NewReader(`{"how":"opened","device":"dev-iphone","character":"me"}`)), map[string]string{"id": "m-1"})
	s.readNotice(httptest.NewRecorder(), r)
	m = rowOf("m-1")
	if len(m.Readers) != 1 || m.Readers[0].Device != "dev-iphone" || m.Readers[0].How != "opened" {
		t.Fatalf("readers %+v", m.Readers)
	}

	flushTraces()
	d, err := mywant.GetTrace(tid.String())
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, sp := range d.Spans {
		names[sp.Name] = true
	}
	for _, l := range d.Logs {
		names[l.Event] = true
	}
	for _, n := range []string{"want.said", "ask.asked", "notice.slot", "row.created", "row.ask.done", "row.read"} {
		if !names[n] {
			t.Fatalf("no %s in the trace: %v", n, names)
		}
	}
	reads, chosen := 0, ""
	for _, l := range d.Logs {
		if l.Event == "row.read" && l.Attrs["row.id"] == "m-1" {
			reads++
		}
		if l.Event == "row.ask.done" {
			chosen, _ = l.Attrs["ask.chosen"].(string)
		}
	}
	if reads != 1 || chosen != `{"0":["傘"]}` {
		t.Fatalf("reads of m-1 %d, chosen %q", reads, chosen)
	}
	for _, l := range d.Logs {
		if l.Event == "row.read" && l.Attrs[mywant.AttrActorID] == "dev-iphone" {
			return
		}
	}
	t.Fatalf("the read not said as the device's: %+v", d.Logs)
}

// An offer answered keeps its reply and who answered, on which device.
func TestOfferAnswerKept(t *testing.T) {
	slotTestServer(t)
	_ = noticeStore().tellOffer(offerRecord("o1", "golf", "goto", "空いてる"))
	noticeAnsweredBy("o1", "いいえ", rowReader{Character: "me", Device: "mac-1"})
	e := rowOf("o1")
	if e.Labels["answer"] != "いいえ" || e.FirstRead() != "answered" || len(e.Readers) != 1 || e.Readers[0].Device != "mac-1" || e.Readers[0].Character != "me" {
		t.Fatalf("row %+v %+v", e.Labels, e.Readers)
	}
}
