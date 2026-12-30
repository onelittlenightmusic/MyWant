package server

// offer_rates.go — how often each kind of offer was taken up, read from the
// hourly counts (stats_batch.go: stats_offers), for the next offer:
//
//   - the model choosing among candidates is told each one's rate — taken up
//     of those answered, and how many — and which kinds are declined most;
//   - a want's offer to its visitor tries its capabilities best-taken first.
//
// Only once enough is counted (offerRateMin answers yes or no): before that
// nothing is said and the order is the type's own. An offer unanswered
// (none) counts neither way: they may not have seen it.
//
// A candidate's rate is read at the finest level with enough answers —
// kind×type×capability, then kind×type, then kind — over the last
// offerRateMonths months, whoever offered and to whom.

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

const (
	offerRateMin      = 10
	offerRateMonths   = 3
	offerAvoidMax     = 3
	offerAvoidAtLeast = 0.5 // declined this often or more to be named
)

type offerTally struct{ Accepted, Declined int64 }

func (t offerTally) decided() int64 { return t.Accepted + t.Declined }

func (t offerTally) rate() float64 {
	if t.decided() == 0 {
		return 0
	}
	return float64(t.Accepted) / float64(t.decided())
}

type offerRateBook struct {
	mu    sync.RWMutex
	level map[string]offerTally // "k|t|c", "k|t", "k"
	now   func() time.Time
}

var offerRates = &offerRateBook{now: time.Now}

// load reads the stats_offers rows (key speaker_kind|person|kind|type|
// capability|trigger|part|month) into tallies by level.
func (b *offerRateBook) load(rows map[string]*statsCounts) {
	from := month(b.now().AddDate(0, -(offerRateMonths - 1), 0))
	level := map[string]offerTally{}
	for key, c := range rows {
		p := strings.Split(key, "|")
		if len(p) != 8 || p[7] < from || c == nil {
			continue
		}
		kind, typ, cap := p[2], p[3], p[4]
		for _, k := range []string{kind + "|" + typ + "|" + cap, kind + "|" + typ, kind, "@" + p[0] + "|" + typ} {
			t := level[k]
			t.Accepted += c.N[offerAccepted]
			t.Declined += c.N[offerDeclined]
			level[k] = t
		}
	}
	b.mu.Lock()
	b.level = level
	b.mu.Unlock()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// of is the rate of an offer of this kind, type and capability, at the
// finest level counted enough; false when none is.
func (b *offerRateBook) of(kind, typ, cap string) (offerTally, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	kind, typ, cap = dash(kind), dash(typ), dash(cap)
	for _, k := range []string{kind + "|" + typ + "|" + cap, kind + "|" + typ, kind} {
		if t, ok := b.level[k]; ok && t.decided() >= offerRateMin {
			return t, true
		}
	}
	return offerTally{}, false
}

// ofSpeaker is how the offers of one kind of speaker (robot, character,
// want) about a type were taken up, counted enough.
func (b *offerRateBook) ofSpeaker(speakerKind, typ string) (offerTally, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	t, ok := b.level["@"+speakerKind+"|"+dash(typ)]
	return t, ok && t.decided() >= offerRateMin
}

// avoided are the offers declined most, counted enough: "kind type#cap".
func (b *offerRateBook) avoided() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	type one struct {
		key string
		t   offerTally
	}
	var all []one
	for k, t := range b.level {
		if !strings.HasPrefix(k, "@") && strings.Count(k, "|") == 2 && t.decided() >= offerRateMin && 1-t.rate() >= offerAvoidAtLeast {
			all = append(all, one{k, t})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].t.rate() != all[j].t.rate() {
			return all[i].t.rate() < all[j].t.rate()
		}
		return all[i].key < all[j].key
	})
	var out []string
	for i, o := range all {
		if i == offerAvoidMax {
			break
		}
		p := strings.Split(o.key, "|")
		out = append(out, fmt.Sprintf("%s（%s）: 断られた %d%%・%d件中", offerKindWords(p[0], p[1], p[2]), p[0], 100-int(o.t.rate()*100+0.5), o.t.decided()))
	}
	return out
}

// offerKindWords says an offer kind for the model.
func offerKindWords(kind, typ, cap string) string {
	w := typ
	if cap != "-" {
		w += "の" + cap
	}
	if typ == "-" {
		w = "want"
	}
	return w
}

// rateWords is what the model reads beside a candidate: "" before enough
// is counted.
func (b *offerRateBook) rateWords(c offerCandidate) string {
	t, ok := b.of(offerKind(c.Key), c.Type, c.Capability)
	if !ok {
		return ""
	}
	return fmt.Sprintf("（受けられた %d%%・%d件中）", int(t.rate()*100+0.5), t.decided())
}

// orderCaps puts a type's capabilities best-taken first for a want's offer
// to its visitor; those not counted enough keep their place among
// themselves, after the counted ones that are taken up more often than not.
func (b *offerRateBook) orderCaps(typ string, caps []mywant.WantCapabilityDef) []mywant.WantCapabilityDef {
	score := func(c mywant.WantCapabilityDef) float64 {
		if t, ok := b.of("visitor", typ, c.Name); ok {
			return t.rate()
		}
		return 0.5
	}
	out := append([]mywant.WantCapabilityDef(nil), caps...)
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) > score(out[j]) })
	return out
}
