package server

// row_trace.go — a row of the notifications log in a trace.
//
// A row keeps the trace it was born in (Trace, a traceparent): the errand
// whose report it is, the want's saying that made a murmur, the murmur a
// question came of. A row born outside any (or kept before rows kept one) is
// in a trace of its own, worked out from its id. What happens to it later —
// read, rated, answered — is logged in that trace, here, where every row
// written passes (the log's OnChange): nothing else has to know about traces.
//
// The row also says what it is joined to (Links), as a record of its own —
// read without any receiver: the murmur a question heard and who said it, the
// wants its answer changed or made, the errand it reported. And who read it
// (Readers): how, when, on which device, as which character.

import (
	"context"
	"sort"
	"strings"
	"sync"

	mywant "mywant/engine/core"

	"go.opentelemetry.io/otel/attribute"
)

// rowLink is what a row is joined to.
type rowLink struct {
	Rel  string `json:"rel"`  // heard_from, said_by, changed, made, caused_by
	Kind string `json:"kind"` // want, character, murmur, errand, outside
	ID   string `json:"id"`
}

// The rels.
const (
	relHeardFrom = "heard_from"
	relSaidBy    = "said_by"
	relChanged   = "changed"
	relMade      = "made"
	relCausedBy  = "caused_by"
)

// rowReader is one reading of a row.
type rowReader struct {
	How       string `json:"how"`
	At        string `json:"at"`
	Device    string `json:"device,omitempty"`
	Character string `json:"character,omitempty"`
}

// rowCtx is the trace a row's later events go in.
func rowCtx(e NotificationEntry) context.Context {
	if e.Trace != "" {
		return mywant.ContextOf(e.Trace)
	}
	return mywant.ContextFor("row", e.ID)
}

// rowTraceparent is a row's trace as a traceparent.
func rowTraceparent(e NotificationEntry) string {
	if e.Trace != "" {
		return e.Trace
	}
	return mywant.Traceparent(rowCtx(e))
}

// addLinks adds links not already there; whether any was.
func addLinks(e *NotificationEntry, ls []rowLink) bool {
	added := false
	for _, l := range ls {
		if l.ID == "" {
			continue
		}
		dup := false
		for _, h := range e.Links {
			if h == l {
				dup = true
				break
			}
		}
		if !dup {
			e.Links = append(append([]rowLink(nil), e.Links...), l)
			added = true
		}
	}
	return added
}

// carryOver keeps on a row written again what was kept on it before: its
// trace (the first it had), links, readers.
func carryOver(e *NotificationEntry, old NotificationEntry) {
	if e.Trace == "" {
		e.Trace = old.Trace
	} else if old.Trace != "" {
		e.Trace = old.Trace
	}
	if len(old.Links) > 0 {
		links := e.Links
		e.Links = old.Links
		addLinks(e, links)
	}
	if len(e.Readers) == 0 {
		e.Readers = old.Readers
	}
	if e.Reads == nil {
		e.Reads = old.Reads
	}
}

// pendingRowTraces: the trace a row about to be written is born in, for
// writers that do not carry one (murmurs, by id).
var pendingRowTraces struct {
	sync.Mutex
	m map[string]string
}

func bornIn(id, traceparent string) {
	if id == "" || traceparent == "" {
		return
	}
	pendingRowTraces.Lock()
	if pendingRowTraces.m == nil {
		pendingRowTraces.m = map[string]string{}
	}
	pendingRowTraces.m[id] = traceparent
	pendingRowTraces.Unlock()
}

func takeBornIn(id string) string {
	pendingRowTraces.Lock()
	defer pendingRowTraces.Unlock()
	tp := pendingRowTraces.m[id]
	delete(pendingRowTraces.m, id)
	return tp
}

// ── What changed, logged ────────────────────────────────────────────────────

// rowsSeen: each row as last logged, to say what changed.
var rowsSeen struct {
	sync.Mutex
	m map[string]rowSeen
}

type rowSeen struct {
	kind, ask, rating string
	notice, murmur    bool
	reads, links      int
	readers           int
}

func seenOf(e NotificationEntry) rowSeen {
	s := rowSeen{kind: e.Kind, notice: e.Notice != nil, murmur: e.Murmur != nil, reads: len(e.Reads), links: len(e.Links), readers: len(e.Readers)}
	if e.Ask != nil {
		s.ask = e.Ask.State
	}
	if e.Notice != nil {
		s.rating = e.Notice.Rating
	}
	if e.Read {
		s.reads++
	}
	return s
}

// seedRowsSeen takes the rows as they are at start, so the first change of
// an old row is said as what it is, not as made.
func seedRowsSeen() {
	m := map[string]rowSeen{}
	noticeStore().eachRow(func(e *NotificationEntry) bool {
		m[e.ID] = seenOf(*e)
		return true
	})
	rowsSeen.Lock()
	rowsSeen.m = m
	rowsSeen.Unlock()
}

// rowChanges is what changed on e since last seen.
func rowChanges(e NotificationEntry) []string {
	now := seenOf(e)
	rowsSeen.Lock()
	if rowsSeen.m == nil {
		rowsSeen.m = map[string]rowSeen{}
	}
	was, had := rowsSeen.m[e.ID]
	rowsSeen.m[e.ID] = now
	rowsSeen.Unlock()
	if !had {
		return []string{"row.created"}
	}
	var out []string
	if now.murmur && !was.murmur {
		out = append(out, "row.murmur")
	}
	if now.notice && !was.notice {
		out = append(out, "row.notice")
	}
	if now.ask != was.ask {
		out = append(out, "row.ask."+now.ask)
	}
	if now.rating != was.rating {
		out = append(out, "row.rated")
	}
	if now.reads > was.reads || now.readers > was.readers {
		out = append(out, "row.read")
	}
	if now.links > was.links {
		out = append(out, "row.linked")
	}
	return out
}

// rowRefs: who is behind a row, and the row as the target.
func rowRefs(e NotificationEntry) (actor mywant.Ref, attrs []attribute.KeyValue) {
	attrs = []attribute.KeyValue{attribute.String("row.id", e.ID), attribute.String("row.kind", rowKind(e))}
	switch {
	case e.Ask != nil:
		actor = mywant.Ref{Kind: mywant.ActorWant, ID: e.Ask.WantID}
		attrs = append(attrs, attribute.String(mywant.AttrWantID, e.Ask.WantID), attribute.String("ask.state", e.Ask.State))
	case e.Notice != nil && e.Notice.Character != "":
		actor = mywant.Ref{Kind: mywant.ActorCharacter, ID: e.Notice.Character}
		attrs = append(attrs, attribute.String(mywant.AttrCharacter, e.Notice.Character))
		if e.Notice.WantID != "" {
			attrs = append(attrs, attribute.String(mywant.AttrWantID, e.Notice.WantID))
		}
	case e.Notice != nil:
		actor = mywant.Ref{Kind: mywant.ActorWant, ID: e.Notice.WantID}
		attrs = append(attrs, attribute.String(mywant.AttrWantID, e.Notice.WantID), attribute.String(mywant.AttrWantType, e.Notice.WantType))
	case e.TargetType == "want":
		actor = mywant.Ref{Kind: mywant.ActorWant, ID: e.TargetID}
		attrs = append(attrs, attribute.String(mywant.AttrWantID, e.TargetID))
	case e.Murmur != nil:
		actor = mywant.Ref{Kind: e.Murmur.Spec.From.Kind, ID: e.Murmur.Spec.From.ID}
	}
	if e.Message != "" {
		attrs = append(attrs, attribute.String(mywant.TextAttrPrefix+"message", e.Message))
	}
	return actor, attrs
}

func rowKind(e NotificationEntry) string {
	if e.Kind != "" {
		return e.Kind
	}
	return "bubble"
}

// traceRowChange logs what changed on a row, in its trace.
func traceRowChange(e NotificationEntry) {
	if !mywant.TracingOn() {
		return
	}
	changes := rowChanges(e)
	if len(changes) == 0 {
		return
	}
	actor, attrs := rowRefs(e)
	target := mywant.Ref{Kind: "row", ID: e.ID}
	ctx := rowCtx(e)
	for _, c := range changes {
		a := append([]attribute.KeyValue(nil), attrs...)
		who := actor
		if c == "row.read" && len(e.Readers) > 0 {
			r := e.Readers[len(e.Readers)-1]
			who = mywant.Ref{Kind: mywant.ActorPerson, ID: r.Device}
			a = append(a, attribute.String("read.how", r.How), attribute.String(mywant.AttrCharacter, r.Character))
		}
		if c == "row.read" && len(e.Readers) == 0 {
			keys := make([]string, 0, len(e.Reads))
			for k := range e.Reads {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			a = append(a, attribute.String("read.how", strings.Join(keys, ",")))
		}
		if c == "row.linked" || c == "row.created" {
			for _, l := range e.Links {
				a = append(a, attribute.String("link."+l.Rel, l.Kind+":"+l.ID))
			}
		}
		mywant.Event(ctx, c, who, target, a...)
	}
}

// askBorn is the trace a want's question is asked in, and what it is joined
// to: the murmur it heard (in that murmur's trace) and who said it; asked of
// nothing heard, a trace of its own, linked to the want's.
func askBorn(w *mywant.Want, heard *mywant.HeardMurmur) (string, []rowLink) {
	who := mywant.Ref{Kind: mywant.ActorWant, ID: w.Metadata.ID}
	attrs := []attribute.KeyValue{attribute.String(mywant.AttrWantID, w.Metadata.ID), attribute.String(mywant.AttrWantType, w.Metadata.Type)}
	if heard == nil || heard.MurmurID == "" {
		ctx, sp := mywant.SpanLinked("ask.asked", who, mywant.Ref{Kind: mywant.ActorPerson}, []string{mywant.Traceparent(mywant.ContextFor(mywant.ActorWant, w.Metadata.ID))}, attrs...)
		sp.End()
		return mywant.Traceparent(ctx), nil
	}
	m := *heard
	links := []rowLink{{Rel: relHeardFrom, Kind: "murmur", ID: m.MurmurID}}
	if m.FromID != "" {
		links = append(links, rowLink{Rel: relSaidBy, Kind: mywant.ActorWant, ID: m.FromID})
	}
	ctx, sp := mywant.Span(mywant.ContextOf(noticeStore().RowTrace(m.MurmurID)), "ask.asked", who, mywant.Ref{Kind: mywant.ActorPerson},
		append(attrs, attribute.String("heard.murmur", m.MurmurID), attribute.String("heard.from", m.FromID))...)
	sp.End()
	return mywant.Traceparent(ctx), links
}
