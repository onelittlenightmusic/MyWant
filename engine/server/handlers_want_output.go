package server

import (
	"context"
	"encoding/json"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"log"
	"strings"
	"time"

	mywant "mywant/engine/core"
)

// A want's new answer is its notification.
//
// There used to be a watcher per kind of news — one polling spotify wants for
// a changed track and composing "♪ <track>" — and nothing at all for the rest:
// a weather want that fetched new weather told nobody. But every want that
// declares a finalResultField already keeps its answers, shaped once, in its
// result history. A new one of those IS the news, for every want alike, so the
// engine announces it (mywant.OnWantOutput) and this records it as the want's
// alert carrying that same entry. The notice, the card's history and the dots
// on the canvas are then three views of one Output, not three data models that
// have to be kept in step.

// RegisterOutputCallback wires the engine's OnWantOutput to the per-want alert
// store and push. Called once during server startup.
func (s *Server) RegisterOutputCallback() {
	// A murmur's hearers are asked here whether they hear it (hear.go).
	mywant.OnHearing = hearOne
	mywant.OnWantOutput = func(w *mywant.Want, out mywant.ResultHistoryEntry) {
		defer func() {
			// A notice must never take down the server.
			if r := recover(); r != nil {
				log.Printf("[want-output] recovered: %v", r)
			}
		}()
		if w == nil || w.Metadata.ID == "" {
			return
		}
		// A new answer (or the want failing) begins the answer's own trace,
		// linked to the want's: where it is said, and what a character comes to
		// tell of it later (character_theme.go), go in there too.
		answerCtx := s.answerContext(w, out)
		traceAnswer(answerCtx, w, out)
		// What it added, each a happening of its own (told_items.go).
		s.notifications.noteEvents(w, out, mywant.Traceparent(answerCtx))
		// Its first answer enters it in its character's ask ledger.
		s.noteHomeAsk(w)
		if s.notifications == nil {
			return
		}
		// Told of at the moments its type names and the want chose
		// (core/result_timings.go): murmured, notified, both or neither.
		tell := w.TellingOf(out)
		if w.HasTimings() {
			s.noteTelling(w, out, tell)
		}
		// Out of the ordinary (irregular timings): the robot's to look at
		// (irregular.go), whether or not the want tells of it itself.
		if len(tell.Irregular) > 0 {
			defer func() { s.noteIrregular(w, tell.Irregular, out) }()
		}
		if !tell.Murmur && !tell.Notify {
			return
		}
		// Its saying, a trace of its own (linked to the want's): the advice,
		// the line voiced, the murmur and the notice of it, and what came of
		// them later — heard, asked, read (row_trace.go).
		// In the answer's trace when the answer has an id.
		sayAttrs := []attribute.KeyValue{attribute.String(mywant.AttrWantID, w.Metadata.ID), attribute.String(mywant.AttrWantType, w.Metadata.Type),
			attribute.Bool("tell.murmur", tell.Murmur), attribute.Bool("tell.notify", tell.Notify)}
		wantTrace := []string{mywant.Traceparent(mywant.ContextFor(mywant.ActorWant, w.Metadata.ID))}
		var said context.Context
		var saySpan trace.Span
		if out.ID != "" {
			said, saySpan = mywant.SpanIn(answerCtx, "want.said", mywant.Ref{Kind: mywant.ActorWant, ID: w.Metadata.ID}, mywant.Ref{}, wantTrace, sayAttrs...)
		} else {
			said, saySpan = mywant.SpanLinked("want.said", mywant.Ref{Kind: mywant.ActorWant, ID: w.Metadata.ID}, mywant.Ref{}, wantTrace, sayAttrs...)
		}
		defer saySpan.End()
		// Its type's advice on it (want_advice.go), told with it.
		{
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			out.Advice = mywant.AdviceOn(ctx, w, out, s.sideScript(mywant.SideScriptAdvice, w.Metadata.Type))
			cancel()
		}
		voiced := s.newsVoiceLine(w, mywant.VoiceEvent{Kind: mywant.VoiceEventOutput, Result: out.Result}, outputMessage(out))
		msg, mood := voiced.Say, voiced.Mood
		// One id for the murmur and the notice of the same answer: what a
		// want that heard it names in its answer, and what a rating of the
		// notice is about.
		murmurID := "notif-" + time.Now().UTC().Format("20060102T150405.000000000")
		bornIn(murmurID, mywant.Traceparent(said))
		saySpan.SetAttributes(attribute.String("row.id", murmurID))
		ev := initiativeEvent{
			Kind: initiativeOutput, WantID: w.Metadata.ID, WantName: w.Metadata.Name,
			WantType: w.Metadata.Type, Message: msg, Moment: w.TimingMoments(tell.Timings),
			NoticeID: murmurID,
		}
		// What it is about (time, place) and why it was said (its timing).
		labels := s.murmurLabels(w, out, voiced.Labels)
		if keys := addedKeys(out.Change); len(keys) > 0 {
			// The items it tells of: read once it reaches them (told_items.go).
			if labels == nil {
				labels = map[string]string{}
			}
			labels[itemsLabel] = encodeItems(keys)
		}
		for k, v := range timingReasonLabels(w, out, tell, ev.Moment) {
			if labels == nil {
				labels = map[string]string{}
			}
			labels[k] = v
		}
		if tell.Murmur {
			// The murmur: the want's alert, its tile's "♪".
			entry := out
			if err := s.notifications.Record(NotificationEntry{
				ID:         murmurID,
				Message:    msg,
				Mood:       mood,
				Kind:       "alert",
				TargetType: "want",
				TargetID:   w.Metadata.ID,
				Output:     &entry,
				Labels:     labels,
			}); err != nil {
				log.Printf("[want-output] failed to record alert for %s: %v", w.Metadata.Name, err)
				return
			}
			// Kept on the want: its last news, said again to whoever stands on
			// it after the notice is read (predefined last_murmur).
			// At which timings, and told to the devices too or not: the
			// bubble that says it again shows which moment and how.
			timings := tell.Timings
			if timings == nil {
				timings = []string{}
			}
			kept := map[string]any{
				"last_murmur":         msg,
				"last_murmur_at":      time.Now().Format(time.RFC3339),
				"last_murmur_timings": timings,
				"last_murmur_notify":  tell.Notify,
			}
			// And its voice as it is now: when that says otherwise, the
			// murmur is said again (murmur_freshen.go).
			if voice, ok := s.voiceNow(w); ok {
				kept[murmurVoiceState] = voice
			}
			mywant.StoreStateMulti(w, kept)
			// Heard by the wants that listen for it (spec.hear, hear.go), with
			// what it is about in set words (its time and place).
			s.hearMurmur(w, murmurID, msg, out, labels)
			// Heard by the characters standing near it too: what moves them,
			// they remember (character_memory.go).
			go s.hearMurmurNearby(w, msg, mood, out.Timings)
		}
		// Pushed at its notify timings: as the want chose, or — the type's
		// default — unless Laya is sure it is routine (push_news.go).
		push := tell.Notify
		// An irregular moment is not Laya's to hold back as routine.
		if push && !tell.NotifyChosen && len(tell.Irregular) == 0 {
			if a, by, ok := s.outputNews(w, msg, ev.Moment); ok {
				ev.News, ev.NewsBy = &a, by
				push = !pushHeld(a, pushNewsThreshold())
				if !push {
					saySpan.SetAttributes(attribute.String("push.held_by", "laya"))
				}
			}
		}
		// Someone asleep in a bed (bed_quiet.go): nothing pushed to the devices
		// — but what the bed hears, set to wake them (an alarm beside it).
		if push && s.asleep() && !s.wakes(w, tell.Timings) {
			push = false
			saySpan.SetAttributes(attribute.String("push.held_by", "asleep"))
		}
		if tell.Notify {
			ev.Push = "sent"
			if !push {
				ev.Push = "held"
			}
			saySpan.SetAttributes(attribute.String("push", ev.Push))
		}
		if tell.Murmur && !characterWantTypes[w.Metadata.Type] {
			s.robotInitiativeNotify(ev)
		}
		if !push {
			return
		}
		title := w.Metadata.Name
		if title == "" {
			title = "MyWant"
		}
		// To the devices, as what was heard by whoever is on it or carries
		// it in their bag — no one, nothing told (notice_slots.go). Kept, and
		// handed on from there: the pages show it as the device's own
		// notification, their character's heard slot rewritten.
		hearers := s.hearersOf(w)
		if len(hearers) == 0 {
			saySpan.SetAttributes(attribute.String("push", "no-hearers"))
			return
		}
		saySpan.SetAttributes(attribute.StringSlice("hearers", hearers))
		// Web Push too: shown under the want's subscription, as the first
		// hearer's slot (its next words replace it).
		_, pushSpan := mywant.Span(said, "push.web", mywant.Ref{Kind: mywant.ActorEngine, ID: "push"}, mywant.Ref{Kind: "slot", ID: heardSlot(hearers[0])})
		s.sendWantPushIn(heardSlot(hearers[0]), w.Metadata.ID, title, msg, "/w/"+w.Metadata.ID)
		pushSpan.End()
		noteNotice(noticeRecord{
			ID: murmurID, WantID: w.Metadata.ID, Want: w.Metadata.Name, WantType: w.Metadata.Type,
			Text: msg, Moment: ev.Moment, Timings: tell.Timings, Labels: labels, News: ev.News, Hearers: hearers,
			Trace: mywant.Traceparent(said),
		})
	}
}

// noticeEvent is the event stream's name for a want's answer it notifies of
// (spec.voice.notify, or its type's say, and not held back by Laya).
const noticeEvent = "notice"

// wantNotice is one such answer, for an open page to show as a notification.
// ID is the same for the same answer, so a device with several pages open
// shows it once.
type wantNotice struct {
	ID     string `json:"id"`
	WantID string `json:"wantId"`
	// WantType: what kind of want said it — a device's notifications of the
	// same kind stack together (the app's thread).
	WantType string `json:"wantType,omitempty"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	// Off: the devices that do not show notices (Devices' 通知, off) — a
	// device finding itself here leaves it.
	Off []string `json:"off,omitempty"`
	// Labels: why it was said (reason, timings, trigger…) and what about.
	Labels map[string]string `json:"labels,omitempty"`
	// Character: the character it is from, when it is a character's
	// (character_timings.go).
	Character string `json:"character,omitempty"`
	// Avatar and Color: theirs, for a device to draw them as the notice's
	// picture (their photo, when they have one, is read from the character).
	Avatar string `json:"avatar,omitempty"`
	Color  string `json:"color,omitempty"`

	// Slot: the device's notification it is shown as — a new notice of the
	// slot replaces the last (notice_slots.go). For: whose slot, when it is
	// what a character heard (heard:<character>): only that character's
	// devices show it. Lines: what the slot holds, newest first (Body,
	// joined). Ask and Choices: a question's, answered from the notification
	// (POST /asks/answer). Quiet: shown without a sound (what was done).
	Slot    string   `json:"slot,omitempty"`
	For     string   `json:"for,omitempty"`
	Lines   []string `json:"lines,omitempty"`
	Ask     string   `json:"ask,omitempty"`
	Choices []string `json:"choices,omitempty"`
	Quiet   bool     `json:"quiet,omitempty"`
}

// newsVoice is a want's news said in its own voice (mywant.WantNewsVoice) —
// what its type's voice script says to it, and how it feels — or plain, as
// given, when the type has no script or the script has nothing to say. For
// the notice and the push alike: the news is told as the tile would tell it.
func (s *Server) newsVoice(w *mywant.Want, ev mywant.VoiceEvent, plain string) (string, string) {
	line := s.newsVoiceLine(w, ev, plain)
	return line.Say, line.Mood
}

// newsVoiceLine is newsVoice with the labels its voice gave the line (time,
// place — for the wants that hear it).
func (s *Server) newsVoiceLine(w *mywant.Want, ev mywant.VoiceEvent, plain string) mywant.VoiceLine {
	script := ""
	if s.wantTypeLoader != nil {
		script = s.wantTypeLoader.GetVoiceScript(w.GetMetadata().Type)
	}
	line := mywant.WantNewsVoice(context.Background(), w, script, ev)
	if line.Say != "" {
		return line
	}
	// No line of its own: the plain words, still with its labels.
	return mywant.VoiceLine{Say: plain, Labels: line.Labels}
}

// outputMessage says an answer in one line, for the places that can only show
// text — a push notification, the notice log.
//
// A string answer is its own sentence. A structured one says it with the
// fields people name things by, and only falls back to its JSON when it has
// none of them.
// answerContext is the trace a want's answer goes in: its own (worked out
// from its id), or — a character's mouth answering with a line said for it in
// a trace (a character come to tell something: the line's murmur, born there)
// — that one, so that what is said of it and who read it are told there too.
func (s *Server) answerContext(w *mywant.Want, out mywant.ResultHistoryEntry) context.Context {
	if s.notifications != nil && w.Metadata.Type == characterChatWantType {
		latest := mywant.GetState[map[string]any](w, ccStateCfg.LatestMessageKey, nil)
		if id, _ := latest[chatMurmurKey].(string); id != "" {
			if tp := s.notifications.RowTrace(id); tp != "" {
				return mywant.ContextOf(tp)
			}
		}
	}
	return mywant.AnswerContext(out.ID)
}

// traceAnswer marks a want's new answer in the answer's trace (ctx):
// want.answered (want.failed for a failure told), with what it is. An answer
// told again at a timing (the same entry, no answer timing) is not marked
// twice.
func traceAnswer(ctx context.Context, w *mywant.Want, out mywant.ResultHistoryEntry) {
	if out.ID == "" || !mywant.TracingOn() {
		return
	}
	name := ""
	for _, t := range out.Timings {
		switch t {
		case mywant.AnswerTiming:
			name = "want.answered"
		case mywant.FailedTiming:
			if name == "" {
				name = "want.failed"
			}
		}
	}
	if name == "" {
		return
	}
	_, sp := mywant.SpanIn(ctx, name, mywant.Ref{Kind: mywant.ActorWant, ID: w.Metadata.ID}, mywant.Ref{},
		[]string{mywant.Traceparent(mywant.ContextFor(mywant.ActorWant, w.Metadata.ID))},
		attribute.String(mywant.AttrWantID, w.Metadata.ID), attribute.String(mywant.AttrWantType, w.Metadata.Type),
		attribute.String("output.id", out.ID), attribute.String("output.timings", strings.Join(out.Timings, ",")),
		attribute.String(mywant.TextAttrPrefix+"answer", outputMessage(out)))
	sp.End()
}

func outputMessage(out mywant.ResultHistoryEntry) string {
	switch v := out.Result.(type) {
	case string:
		return truncateRunes(strings.TrimSpace(v), 120)
	case map[string]any:
		for _, k := range []string{"summary", "title", "name", "datetime", "text"} {
			if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
				return truncateRunes(strings.TrimSpace(s), 120)
			}
		}
	case []any:
		return fmt.Sprintf("%d件", len(v))
	}
	// An answer with no words of its own (a position) said by what its want
	// wrote beside it.
	if s, ok := out.Fields["summary"].(string); ok && strings.TrimSpace(s) != "" {
		return truncateRunes(strings.TrimSpace(s), 120)
	}
	b, err := json.Marshal(out.Result)
	if err != nil {
		return "新しい結果"
	}
	return truncateRunes(string(b), 120)
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// noteTelling shows in the robot's chat, as a processing line, how a want
// told of its answer — the timings it came at, and whether it murmured and
// notified at them:
//
//	timing want=Spotify at=album murmur=yes notify=no(chosen)
func (s *Server) noteTelling(w *mywant.Want, out mywant.ResultHistoryEntry, tell mywant.Telling) {
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	notify := yes(tell.Notify)
	if tell.NotifyChosen {
		notify += "(chosen)"
	}
	at := strings.Join(tell.Timings, ",")
	if at == "" {
		at = "-"
	}
	s.robotChatTrace("timing", map[string]any{
		"want": w.Metadata.Name, "wantId": w.Metadata.ID, "at": at,
		"murmur": yes(tell.Murmur), "notify": notify,
	}, []string{"want", "at", "murmur", "notify"})
}
