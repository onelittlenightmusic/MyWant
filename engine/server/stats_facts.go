package server

// stats_facts.go — a few numbers from the hourly statistics (stats_batch.go),
// put in the words the robot's model reads when it judges a want's news
// (outputNewsText's callers): how often the person comes to wants of this
// type at this time of day, and how often the robot's offers about them were
// taken up. Written into the decision as they were then, so what Laya learns
// from is what it read — never worked out again later, from statistics that
// have since counted what came of it.
//
// Short (the Neural Engine reads 96 tokens with the questions), and only
// what is counted enough: nothing before.

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

const statsFactsMinVisits = 3

type storyFactBook struct {
	mu     sync.RWMutex
	visits map[string]int64 // character|type|part, the last offerRateMonths months
	now    func() time.Time
}

var storyFacts = &storyFactBook{now: time.Now}

// load reads stats_story rows (character|type|part|month).
func (b *storyFactBook) load(rows map[string]*statsCounts) {
	from := month(b.now().AddDate(0, -(offerRateMonths - 1), 0))
	v := map[string]int64{}
	for key, c := range rows {
		p := strings.Split(key, "|")
		if len(p) != 4 || p[3] < from || c == nil {
			continue
		}
		v[p[0]+"|"+p[1]+"|"+p[2]] += c.N["arrive"]
	}
	b.mu.Lock()
	b.visits = v
	b.mu.Unlock()
}

func (b *storyFactBook) visitsOf(character, typ, part string) int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.visits[character+"|"+typ+"|"+part]
}

// usualPart is the part of the day character most comes to wants of typ in,
// and how many times then; "" when never.
func (b *storyFactBook) usualPart(character, typ string) (string, int64) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	best, most := "", int64(0)
	for _, p := range dayParts {
		if n := b.visits[character+"|"+typ+"|"+p.Name]; n > most {
			best, most = p.Name, n
		}
	}
	return best, most
}

// newsFacts is what is added to a want's news as Laya reads it: "" when
// nothing is counted enough.
func newsFacts(person, wantType string, at time.Time) string {
	if wantType == "" {
		return ""
	}
	var b strings.Builder
	part := dayPart(at)
	if person != "" {
		if n := storyFacts.visitsOf(person, wantType, part); n >= statsFactsMinVisits {
			fmt.Fprintf(&b, "%sに本人が来た: %d回。", part, n)
		}
	}
	if t, ok := offerRates.ofSpeaker("robot", wantType); ok {
		fmt.Fprintf(&b, "勧めを受けた: %d%%。", int(t.rate()*100+0.5))
	}
	return b.String()
}
