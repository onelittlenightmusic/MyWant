package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
)

func statsRows(t *testing.T, dir, name string) map[string]*statsCounts {
	t.Helper()
	st, err := openStatsTable(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	return st.rows
}

func useOfferLog(t *testing.T, dir string) {
	t.Helper()
	saved := offerLog
	offerLog = &offerLogStore{dir: dir}
	savedRates := offerRates
	offerRates = &offerRateBook{now: time.Now}
	t.Cleanup(func() { offerLog, offerRates = saved, savedRates })
}

func TestStatsCountsOffersOnce(t *testing.T) {
	dir := t.TempDir()
	useOfferLog(t, dir)
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.Local)
	b := &statsBatch{dir: dir, stories: filepath.Join(dir, "none"), now: func() time.Time { return now }}

	base := offerRow{SpeakerKind: "robot", Speaker: "robot", Person: "chr-a", Trigger: "news", Kind: "usual_next", Type: "weather"}
	yes := offerLog.made(base, now.Add(-3*time.Hour))
	no := offerLog.made(base, now.Add(-3*time.Hour+time.Second))
	quiet := offerLog.made(base, now.Add(-2*time.Hour))
	fresh := offerLog.made(base, now.Add(-time.Minute))
	offerLog.answered(yes, offerAccepted, now)
	offerLog.answered(no, offerDeclined, now)
	offerLog.answered(no, offerAccepted, now) // the first answer stands

	b.run()
	key := statsKey("robot", "chr-a", "usual_next", "weather", "", "news", "朝", "2026-12")
	rows := statsRows(t, dir, "stats_offers")
	c := rows[key]
	if c == nil {
		t.Fatalf("no row %s in %v", key, rows)
	}
	if c.N["made"] != 4 || c.N[offerAccepted] != 1 || c.N[offerDeclined] != 1 || c.N[offerNone] != 1 {
		t.Fatalf("counts: %v", c.N)
	}

	// Run again: nothing more. The quiet one answered late: none → accepted.
	b.run()
	offerLog.answered(quiet, offerAccepted, now)
	offerLog.answered(fresh, offerDeclined, now)
	b.run()
	c = statsRows(t, dir, "stats_offers")[key]
	if c.N["made"] != 4 || c.N[offerAccepted] != 2 || c.N[offerDeclined] != 2 || c.N[offerNone] != 0 {
		t.Fatalf("after late answers: %v", c.N)
	}

	// Old rows are let go.
	b.now = func() time.Time { return now.Add(offerLogKeep + time.Hour) }
	b.run()
	if n := len(offerLog.rows()); n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

func TestStatsCountsStoriesFromWhereItLeftOff(t *testing.T) {
	dir := t.TempDir()
	stories := filepath.Join(dir, "stories")
	ch := filepath.Join(stories, "chr-a")
	if err := os.MkdirAll(ch, 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 30, 8, 0, 0, 0, time.Local)
	ev := func(kind, typ string, d time.Duration) string {
		e := wcEvent(kind, "chr-a", "want-"+typ, at.Add(d))
		if e.To != nil {
			e.To.Type = typ
		}
		if e.From != nil {
			e.From.Type = typ
		}
		data, _ := json.Marshal(e)
		return string(data) + "\n"
	}
	file := filepath.Join(ch, "2026-12-30.jsonl")
	first := ev(ws.StoryKindWantArrive, "weather", 0) + ev(ws.StoryKindWantOpen, "weather", time.Minute) +
		ev(ws.StoryKindWantLeave, "weather", 2*time.Minute)
	// A line still being written is left for the next time.
	if err := os.WriteFile(file, []byte(first+`{"at":"2026`), 0o644); err != nil {
		t.Fatal(err)
	}
	b := &statsBatch{dir: dir, stories: stories, now: func() time.Time { return at }}
	if n, err := b.countStories(); err != nil || n != 3 {
		t.Fatalf("first: %d %v", n, err)
	}
	rest := ev(ws.StoryKindWantArrive, "transit_search", 5*time.Minute)
	if err := os.WriteFile(file, []byte(first+rest), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := b.countStories(); err != nil || n != 1 {
		t.Fatalf("second: %d %v", n, err)
	}
	if n, _ := b.countStories(); n != 0 {
		t.Fatalf("third counted %d again", n)
	}
	rows := statsRows(t, dir, "stats_story")
	w := rows[statsKey("chr-a", "weather", "朝", "2026-12")]
	if w == nil || w.N["arrive"] != 1 || w.N["open"] != 1 || w.N["seconds"] != 120 || w.By["next"]["transit_search"] != 1 {
		t.Fatalf("weather: %+v (%v)", w, rows)
	}
}

func TestStatsCountsWhatTheBondsGrew(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.Local)
	c := &wantContextStore{dir: dir, now: func() time.Time { return now }}
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", now))
	c.note(wcEvent(ws.StoryKindWantLeave, "chr-a", "want-1", now.Add(time.Minute)))
	b := &statsBatch{dir: dir, stories: filepath.Join(dir, "none"), bonds: c, now: func() time.Time { return now }}
	if _, err := b.countBonds(); err != nil {
		t.Fatal(err)
	}
	key := statsKey("chr-a", "weather", "2026-12")
	if r := statsRows(t, dir, "stats_bonds")[key]; r == nil || r.N["visits"] != 1 || r.N["wants"] != 1 {
		t.Fatalf("first: %+v", r)
	}
	// Nothing new: nothing added.
	if _, err := b.countBonds(); err != nil {
		t.Fatal(err)
	}
	if r := statsRows(t, dir, "stats_bonds")[key]; r.N["visits"] != 1 {
		t.Fatalf("counted twice: %+v", r)
	}
	// Another visit an hour on.
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", now.Add(time.Hour)))
	_, _ = b.countBonds()
	if r := statsRows(t, dir, "stats_bonds")[key]; r.N["visits"] != 2 || r.N["wants"] != 1 {
		t.Fatalf("second visit: %+v", r)
	}
}

func TestOfferRatesOnlyOnceCounted(t *testing.T) {
	book := &offerRateBook{now: func() time.Time { return time.Date(2026, 12, 30, 9, 0, 0, 0, time.Local) }}
	rows := map[string]*statsCounts{
		statsKey("robot", "chr-a", "usual_next", "weather", "", "news", "朝", "2026-12"): {N: map[string]int64{offerAccepted: 3, offerDeclined: 2}},
	}
	book.load(rows)
	c := offerCandidate{Key: "usual_next:weather-1", Type: "weather"}
	if w := book.rateWords(c); w != "" {
		t.Fatalf("too few counted, yet: %q", w)
	}
	rows[statsKey("robot", "chr-a", "usual_next", "weather", "", "chat_open", "夜", "2026-11")] = &statsCounts{N: map[string]int64{offerAccepted: 1, offerDeclined: 4}}
	rows[statsKey("robot", "chr-a", "usual_next", "weather", "", "news", "朝", "2026-01")] = &statsCounts{N: map[string]int64{offerAccepted: 100}} // too old
	book.load(rows)
	if w := book.rateWords(c); w != "（受けられた 40%・10件中）" {
		t.Fatalf("rate: %q", w)
	}
	if a := book.avoided(); len(a) != 1 || !strings.Contains(a[0], "断られた 60%") {
		t.Fatalf("avoided: %v", a)
	}
	// A kind counted enough as a whole speaks for a type not counted yet.
	if w := book.rateWords(offerCandidate{Key: "usual_next:x", Type: "transit_search"}); w == "" {
		t.Fatal("the kind's rate not used")
	}

	// A want's offer: its capabilities best-taken first.
	book.load(map[string]*statsCounts{
		statsKey("want", "chr-a", "visitor", "gmail", "restart", "stay", "朝", "2026-12"):   {N: map[string]int64{offerAccepted: 1, offerDeclined: 9}},
		statsKey("want", "chr-a", "visitor", "gmail", "mark_read", "stay", "朝", "2026-12"): {N: map[string]int64{offerAccepted: 9, offerDeclined: 1}},
	})
	caps := book.orderCaps("gmail", []mywant.WantCapabilityDef{{Name: "restart"}, {Name: "memo"}, {Name: "mark_read"}})
	if caps[0].Name != "mark_read" || caps[2].Name != "restart" {
		t.Fatalf("order: %v %v %v", caps[0].Name, caps[1].Name, caps[2].Name)
	}
}

func TestNewsFactsOnlyWhenCounted(t *testing.T) {
	at := time.Date(2026, 12, 30, 21, 0, 0, 0, time.Local)
	saved, savedRates := storyFacts, offerRates
	t.Cleanup(func() { storyFacts, offerRates = saved, savedRates })
	storyFacts = &storyFactBook{now: func() time.Time { return at }}
	offerRates = &offerRateBook{now: func() time.Time { return at }}
	if f := newsFacts("chr-a", "weather", at); f != "" {
		t.Fatalf("nothing counted, yet: %q", f)
	}
	storyFacts.load(map[string]*statsCounts{statsKey("chr-a", "weather", "夜", "2026-12"): {N: map[string]int64{"arrive": 12}}})
	offerRates.load(map[string]*statsCounts{
		statsKey("robot", "chr-a", "restart", "weather", "", "news", "夜", "2026-12"): {N: map[string]int64{offerAccepted: 4, offerDeclined: 6}},
	})
	if f := newsFacts("chr-a", "weather", at); f != "夜に本人が来た: 12回。勧めを受けた: 40%。" {
		t.Fatalf("facts: %q", f)
	}
}
