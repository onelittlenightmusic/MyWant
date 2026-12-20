package server

// murmur_freshen.go — a murmur kept over a tile (its last_murmur) is said
// again when it is no longer so.
//
// A want's murmur is said at its timings (handlers_want_output.go) and kept
// over its tile until the next one; nothing said when it stops being true.
// Gmail said 「20件」 long after nothing was unread. So with each murmur the
// want's standing voice at that moment is kept too (last_murmur_voice: what
// its voice script says of it as it is, to no one in particular), and when
// that voice says something else now, the want has changed under its murmur:
// it is said again in the voice's words now, or taken down if its voice has
// nothing to say. Only over its tile — not told to the devices, not heard by
// other wants: a correction, not news.
//
// What it costs: the voice is cached against the want (want_voice.go), so the
// script runs again only for a want that changed; and only wants with a
// murmur up and a voice script are looked at, once a minute each — a script
// started on every change was a whole Machine's CPU on fly (mywant-rca:
// mywant@0fd46a4).

import (
	"context"
	"time"

	mywant "mywant/engine/core"
)

const (
	// murmurVoiceState is the voice the want had when its murmur was said.
	murmurVoiceState = "last_murmur_voice"
	// murmurFreshenEvery is how often the murmurs up are looked at.
	murmurFreshenEvery = time.Minute
)

// voiceNow is what w's voice says of it now, to no one in particular; "" when
// its type has no voice script (it is then never freshened).
func (s *Server) voiceNow(w *mywant.Want) (string, bool) {
	if s.wantTypeLoader == nil {
		return "", false
	}
	script := s.wantTypeLoader.GetVoiceScript(w.Metadata.Type)
	if script == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return mywant.WantVoice(ctx, w, script).Say, true
}

// freshenMurmurs looks at every want with a murmur up, once a minute.
func (s *Server) freshenMurmurs() {
	t := time.NewTicker(murmurFreshenEvery)
	defer t.Stop()
	for range t.C {
		if s.globalBuilder == nil {
			continue
		}
		for _, w := range s.globalBuilder.GetWants() {
			s.freshenMurmur(w)
		}
	}
}

// freshenMurmur says w's murmur again if its voice says otherwise now (see
// the file's head).
func (s *Server) freshenMurmur(w *mywant.Want) {
	said := mywant.GetCurrent(w, "last_murmur", "")
	then := mywant.GetCurrent(w, murmurVoiceState, "")
	if said == "" || then == "" {
		return
	}
	now, ok := s.voiceNow(w)
	if !ok || now == then {
		return
	}
	if now == "" {
		mywant.StoreStateMulti(w, map[string]any{"last_murmur": "", murmurVoiceState: ""})
		return
	}
	mywant.StoreStateMulti(w, map[string]any{
		"last_murmur":         now,
		"last_murmur_at":      time.Now().Format(time.RFC3339),
		"last_murmur_timings": []string{},
		"last_murmur_notify":  false,
		murmurVoiceState:      now,
	})
}
