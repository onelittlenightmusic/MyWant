package server

// The conversations on the board: every pair of wants that has talked (one
// heard the other's murmur, hear.go), the latest of each pair, kept in
// ~/.mywant/converse.json so they outlive a restart. The board draws them all
// as it opens (GET /api/v1/converse), and each new one as it comes (the
// converse event) — a page opened later, or by another character, sees the
// same talk as one open when it happened.
//
//	GET /api/v1/converse → [{from, to, murmurId, at}]

import (
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

var (
	conversesMu sync.Mutex
	converses   map[string]wantConverse // by pair, either way round
)

func conversesFile() string { return initiativeHomeFile("converse.json") }

func conversePair(c wantConverse) string {
	a, b := c.From, c.To
	if b < a {
		a, b = b, a
	}
	return a + "|" + b
}

// loadConversesLocked reads the kept conversations, once.
func loadConversesLocked() {
	if converses != nil {
		return
	}
	converses = map[string]wantConverse{}
	data, err := os.ReadFile(conversesFile())
	if err != nil {
		return
	}
	var list []wantConverse
	if json.Unmarshal(data, &list) == nil {
		for _, c := range list {
			converses[conversePair(c)] = c
		}
	}
}

// noteConverse keeps a conversation: the pair's latest.
func noteConverse(c wantConverse) {
	if c.At == "" {
		c.At = time.Now().Format(time.RFC3339)
	}
	conversesMu.Lock()
	defer conversesMu.Unlock()
	loadConversesLocked()
	converses[conversePair(c)] = c
	list := make([]wantConverse, 0, len(converses))
	for _, v := range converses {
		list = append(list, v)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].At < list[j].At })
	if data, err := json.MarshalIndent(list, "", "  "); err == nil {
		tmp := conversesFile() + ".tmp"
		if os.WriteFile(tmp, data, 0o644) == nil {
			_ = os.Rename(tmp, conversesFile())
		}
	}
}

// converseKeepFor: a pair that has not talked for this long is not talking.
const converseKeepFor = 7 * 24 * time.Hour

// stillTalking: the pair talks still — the one that heard listens for the
// one that spoke still (its spec.hear names its type, or it by name), and
// they talked within converseKeepFor. A pair whose hearing was taken away
// (a checklist the chime and the fireworks no longer hear) is quiet at
// once; one that simply stopped talking, after a week.
func stillTalking(c wantConverse, speaker, hearer *mywant.Want, now time.Time) bool {
	if speaker == nil || hearer == nil {
		return false
	}
	if at, err := time.Parse(time.RFC3339, c.At); err == nil && now.Sub(at) > converseKeepFor {
		return false
	}
	spec := hearer.GetSpec()
	if spec == nil {
		return false
	}
	for _, h := range spec.Hear {
		if h.Type == speaker.Metadata.Type || h.Type == speaker.Metadata.Name {
			return true
		}
	}
	return false
}

// listConverses handles GET /api/v1/converse: every pair that is talking
// still (stillTalking), both of them there, oldest first.
func (s *Server) listConverses(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.handleOptions(w, r)
		return
	}
	present := map[string]*mywant.Want{}
	if s.globalBuilder != nil {
		for _, want := range s.globalBuilder.GetWants() {
			present[want.Metadata.ID] = want
		}
	}
	now := time.Now()
	conversesMu.Lock()
	loadConversesLocked()
	list := make([]wantConverse, 0, len(converses))
	for _, c := range converses {
		if stillTalking(c, present[c.From], present[c.To], now) {
			list = append(list, c)
		}
	}
	conversesMu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if list[i].At != list[j].At {
			return list[i].At < list[j].At
		}
		return strings.Compare(conversePair(list[i]), conversePair(list[j])) < 0
	})
	s.JSONResponse(w, http.StatusOK, list)
}
