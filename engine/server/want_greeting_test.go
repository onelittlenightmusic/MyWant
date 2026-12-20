package server

import (
	"context"
	"strings"
	"testing"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
)

func TestWantOccasions(t *testing.T) {
	saved := wantBondStages
	defer func() { wantBondStages = saved }()
	wantBondStages = append(wantBondStages[:0:0], saved...)
	wantBondStages[1].Score, wantBondStages[2].Score, wantBondStages[3].Score = 3, 15, 50

	now := time.Date(2026, 12, 19, 21, 0, 0, 0, time.Local) // 夜
	c := &wantContextStore{dir: t.TempDir(), now: func() time.Time { return now }}
	occ := func(ch string) string {
		c.mu.Lock()
		defer c.mu.Unlock()
		b := c.byWant["want-1"].Characters[ch]
		o, ok := b.occasionOf(now)
		if !ok {
			return ""
		}
		return o.Key
	}

	// Asked as they step on, before the visit is counted: the first meeting.
	c.note(wcEvent(ws.StoryKindWantOpen, "chr-a", "want-1", now.Add(-time.Minute)))
	if got := occ("chr-a"); got != "first" {
		t.Errorf("before the first visit: %q", got)
	}
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", now))
	if got := occ("chr-a"); got != "first" {
		t.Errorf("at the first visit: %q", got)
	}
	c.note(wcEvent(ws.StoryKindWantLeave, "chr-a", "want-1", now.Add(time.Minute)))

	// Ten days later: back after more than a week, and it found answers.
	later := now.AddDate(0, 0, 10)
	c.now = func() time.Time { return later }
	c.mu.Lock()
	o, _ := c.byWant["want-1"].Characters["chr-a"].occasionOf(later)
	c.mu.Unlock()
	if o.Key != "away_7" || !strings.Contains(o.Fact, "1週間以上ぶり") {
		t.Errorf("made ahead for the visit to come: %+v", o)
	}
	c.note(wcEvent(ws.StoryKindWantArrive, "chr-a", "want-1", later))
	c.noteExperience("want-1", "chr-a", 0)
	c.mu.Lock()
	b := c.byWant["want-1"].Characters["chr-a"]
	one, four := 1, 4
	b.ExperienceAtPrev, b.ExperienceAtArrive = &one, &four
	o, _ = b.occasionOf(later)
	c.mu.Unlock()
	// On it now, what it found meanwhile is known.
	if o.Key != "away_7_missed" || !strings.Contains(o.Fact, "来ない間も") {
		t.Errorf("on it: %+v", o)
	}
}

func TestCleanGreeting(t *testing.T) {
	for in, want := range map[string]string{
		"はじめて会ったね":                   "はじめて会ったね",
		"「久しぶりだね、会えてうれしいよ」\n":        "久しぶりだね、会えてうれしいよ",
		"- 特別なこと: 25回目":              "",
		strings.Repeat("ながい", 20):    "",
		"ずっと通ってくれて、とうとう相棒と呼べる仲になったね": "",
	} {
		got, ok := cleanGreeting(in, "ずっと通ってくれて、とうとう相棒と呼べる仲になった")
		if (want == "") == ok || got != want {
			t.Errorf("cleanGreeting(%q) = %q %v", in, got, ok)
		}
	}
}

func TestWantGreeterMakesAhead(t *testing.T) {
	now := time.Now()
	c := &wantContextStore{dir: t.TempDir(), now: func() time.Time { return now }}
	g := newWantGreeter(nil, c)
	asked := 0
	g.generate = func(_ context.Context, prompt string) (string, modelBy, error) {
		asked++
		if !strings.Contains(prompt, "はじめて会った") {
			t.Errorf("prompt: %s", prompt)
		}
		return "はじめまして、よろしくね", modelByServer, nil
	}
	c.note(wcEvent(ws.StoryKindWantOpen, "chr-a", "want-1", now))
	if got := c.greeting("want-1", "chr-a"); got != "" {
		t.Fatalf("not made yet, but %q", got)
	}
	g.make(greetJob{"want-1", "chr-a"})
	if got := c.greeting("want-1", "chr-a"); got != "はじめまして、よろしくね" {
		t.Fatalf("greeting = %q", got)
	}
	g.make(greetJob{"want-1", "chr-a"}) // made: not asked again
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	// A failed one is not asked again within a day.
	c2 := &wantContextStore{dir: t.TempDir(), now: func() time.Time { return now }}
	g2 := newWantGreeter(nil, c2)
	g2.generate = func(context.Context, string) (string, modelBy, error) { asked++; return "", modelByServer, nil }
	c2.note(wcEvent(ws.StoryKindWantOpen, "chr-a", "want-1", now))
	g2.make(greetJob{"want-1", "chr-a"})
	g2.make(greetJob{"want-1", "chr-a"})
	if asked != 2 {
		t.Errorf("a failure was asked again at once (asked %d)", asked)
	}
}

func TestGreetingSentence(t *testing.T) {
	for in, want := range map[string]string{"おかえりなさい": "おかえりなさい。", "久しぶり！": "久しぶり！", "Welcome back": "Welcome back.", "Hi!": "Hi!"} {
		if got := greetingSentence(in); got != want {
			t.Errorf("greetingSentence(%q) = %q", in, got)
		}
	}
}

// The occasions of what is kept by rule: named and told since the visit
// before; on the day's first visit, asked again, the usual next, asked often.
func TestWantOccasionsKept(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.Local)
	ts := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	base := func() *wantBond {
		return &wantBond{Visits: 4, FirstMetAt: ts(-72 * time.Hour), LastSeenAt: ts(-24 * time.Hour),
			ArriveAt: ts(-24 * time.Hour), PrevArriveAt: ts(-48 * time.Hour), StageAtArrive: "new"}
	}
	key := func(b *wantBond) string { o, _ := b.occasionOf(now); return o.Key }

	b := base()
	b.Moments = []wantBondEvent{{Rule: "named", At: ts(-23 * time.Hour), Detail: map[string]string{"name": "てんき"}}}
	if o, _ := b.occasionOf(now); o.Key != "named" || !strings.Contains(o.Fact, "てんき") {
		t.Fatalf("named: %v", o)
	}
	b = base()
	b.Told = &wantBondEvent{Rule: "told", At: ts(-time.Hour), Detail: map[string]string{"said": "気になることができた：「傘を忘れないでね」"}}
	if o, _ := b.occasionOf(now); !strings.HasPrefix(o.Key, "told_") || !strings.Contains(o.Fact, "傘を忘れないでね") || strings.Contains(o.Fact, "「") {
		t.Fatalf("told: %v", o)
	}
	b = base()
	b.Unanswered = map[string]wantBondEvent{"rounds": {Rule: "reask", At: ts(-30 * time.Hour)}}
	if key(b) != "reask_rounds" {
		t.Fatalf("reask: %v", key(b))
	}
	b = base()
	b.Next = map[string]*wantBondTally{"want-t": {Count: 5, LastAt: ts(-24 * time.Hour), Name: "乗り換え"}}
	b.Asked = map[string]*wantBondTally{"forecast": {Count: 3, LastAt: ts(-24 * time.Hour)}}
	if key(b) != "next_want-t" {
		t.Fatalf("next: %v", key(b))
	}
	b.Next = nil
	if key(b) != "asked_forecast" {
		t.Fatalf("asked: %v", key(b))
	}
	// Not the day's first visit: none of these.
	b.LastSeenAt = ts(-time.Hour)
	if o, ok := b.occasionOf(now); ok {
		t.Fatalf("a second visit today: %v", o)
	}
}
