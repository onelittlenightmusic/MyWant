package server

// murmur_freshen.go — a murmur kept over a tile is said again when no longer true: the voice at that moment
// (last_murmur_voice) is compared with its voice now, once a minute, for wants with a murmur and a voice script
// (cached in want_voice.go); only over the tile.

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
