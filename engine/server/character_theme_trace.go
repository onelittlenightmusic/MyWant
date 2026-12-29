package server

// character_theme_trace.go — a character come to tell something, in the trace
// of the answer it tells of (mywant.AnswerContext): the want's answer came
// (want.answered), the character's trigger held of it by its type's tell
// (theme.tell: which capability, the tell's conditions, the thing told of and
// when it is), the walk up to the person (theme.walk), the line said and the
// notice sent (rows born in the trace), the visit (theme.visit), and what the
// person did about it (visit.shown / visit.yes / visit.later / visit.dismissed
// / visit.ignored / visit.expired).
//
// Only what sets off (or is held on a quiet day of the trial) is traced: the
// triggers are read every themeTick, and a span for each look would be the
// same thing written again and again.

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	mywant "mywant/engine/core"
)

// themeSpan starts theme.tell: c sets off to tell person w (held: why not, on
// a quiet day of the trial). In the answer's trace when w names its answer,
// else a trace of its own; linked to the want's either way.
func themeSpan(c mywant.Character, person string, w themeWord, held string) (context.Context, trace.Span) {
	var links []string
	if w.WantID != "" {
		links = append(links, mywant.Traceparent(mywant.ContextFor(mywant.ActorWant, w.WantID)))
	}
	attrs := []attribute.KeyValue{
		attribute.String("tell.capability", w.Kind), attribute.String("tell.key", w.Key),
		attribute.String(mywant.TextAttrPrefix+"say", w.Text),
	}
	for k, v := range map[string]string{mywant.AttrWantID: w.WantID, mywant.AttrWantType: w.WantType,
		"tell.rule": w.Rule, "output.id": w.Answer, "theme.held": held} {
		if v != "" {
			attrs = append(attrs, attribute.String(k, v))
		}
	}
	if !w.At.IsZero() {
		attrs = append(attrs, attribute.String("tell.at", w.At.Format(time.RFC3339)))
	}
	if c.Watch != nil {
		attrs = append(attrs, attribute.Int("theme.per_day", c.Watch.Most()))
	}
	who, to := mywant.Ref{Kind: mywant.ActorCharacter, ID: c.ID}, mywant.Ref{Kind: mywant.ActorCharacter, ID: person}
	if w.Answer != "" {
		return mywant.SpanIn(mywant.AnswerContext(w.Answer), "theme.tell", who, to, links, attrs...)
	}
	return mywant.SpanLinked("theme.tell", who, to, links, attrs...)
}

// themeEvent logs what became of a visit in its trace (traceparent): who
// did it (from), to whom — both characters (a person is theirs).
func themeEvent(traceparent, name, from, to string, attrs ...attribute.KeyValue) {
	if traceparent == "" || !mywant.TracingOn() {
		return
	}
	mywant.Event(mywant.ContextOf(traceparent), name, mywant.Ref{Kind: mywant.ActorCharacter, ID: from},
		mywant.Ref{Kind: mywant.ActorCharacter, ID: to}, attrs...)
}

// visitBy is who ended a visit so: the character, gone back unanswered or too
// late; else the person (answered, the notice swept away).
func visitBy(v *themeVisit, how string) (from, to string) {
	if how == "ignored" || how == "expired" {
		return v.Character, v.Person
	}
	return v.Person, v.Character
}
