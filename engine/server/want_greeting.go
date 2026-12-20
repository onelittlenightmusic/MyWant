package server

// want_greeting.go — the word a want greets someone with, as their bond has
// grown (want_context.go): made ahead by a model, said in front of its line.
//
// What is said is not written here. Here is only the policy — on which
// occasions a want has something to say to whoever comes to it, and what it
// is about:
//
//	first     the first time they meet
//	stage_*   the visit a stage was reached (acquainted, friend, partner)
//	visits_N  the 10th, 25th, 50th … visit
//	away_*    back after days away (3, 7, 30), and whether it found answers
//	          meanwhile
//	usual_*   a friend's first visit of the day, in the part of the day they
//	          usually come
//
// The words are a model's (generateText: a device's Apple model, else this
// server's fmtool), in the want's own voice — what a weather want says to a
// friend back after a week is its own. The model is slow for a tile stepped
// on (0.5–2s warm, up to 9s cold — mywant-rca attempt:fm-bond-voice-latency),
// so nothing waits for it: a greeting is made while they are away — as they
// step off (the next visit's milestone, stage, usual part) and once an hour
// for the bonds whose time apart has reached a step — and kept in the bond
// (greetings). A visit whose greeting is not made yet says its line alone.
//
// Only the greeting is made: the line after it (how the weather is now) is
// the want's own, said as it is when they arrive, so a greeting made days
// ahead says nothing stale. What a model gives that is not a greeting — too
// long, a copy of what it was told, the instructions said back — is thrown
// away, and tried again a day later.

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	mywant "mywant/engine/core"
)

const (
	// greetMax: a greeting longer than this (in characters) is not one.
	greetMax = 40
	// greetRetry: a greeting that failed is not asked for again before this.
	greetRetry = 24 * time.Hour
	// greetDeviceWait: how long a greeting waits for a device's model before
	// this server's own does it — nobody is waiting for it.
	greetDeviceWait = 20 * time.Second
	greetTimeout    = 2 * time.Minute
	greetSweepEvery = time.Hour
	greetSweepFirst = 2 * time.Minute
)

// wantOccasion is something a want has to greet someone with: its key (what
// the greeting is kept under) and what it is about, in plain words for the
// model.
type wantOccasion struct {
	Key  string
	Fact string
}

var wantOccasionStageFacts = map[string]string{
	"acquainted": "何度か来てくれて、顔を覚えた",
	"friend":     "よく来てくれるので、もう仲よしになった",
	"partner":    "ずっと通ってくれて、とうとう相棒と呼べる仲になった",
}

// arrival is the bond as it is at the visit now: as counted when they stand
// on it, else as it would be if they arrived at now (the voice is asked as
// they step on, perhaps before the visit is counted; a greeting is made
// ahead for the visit to come). away is the days since the visit before, -1
// unknown; missed, what the want found meanwhile, -1 unknown; newDay, whether
// it is their first visit of the day.
func (b *wantBond) arrival(now time.Time) (v wantBond, away, missed int, newDay bool) {
	v = *b
	away, missed = -1, -1
	day := func(s string) string {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return ""
		}
		return t.In(time.Local).Format("2006-01-02")
	}
	if b.StandingSince != "" || b.continuing(now) {
		// On it, or back within the visit: the visit as it began.
		a, errA := time.Parse(time.RFC3339, b.ArriveAt)
		p, errP := time.Parse(time.RFC3339, b.PrevArriveAt)
		if errA == nil && errP == nil {
			away = int(a.Sub(p).Hours() / 24)
		}
		if b.ExperienceAtArrive != nil && b.ExperienceAtPrev != nil && *b.ExperienceAtArrive >= *b.ExperienceAtPrev {
			missed = *b.ExperienceAtArrive - *b.ExperienceAtPrev
		}
		newDay = b.PrevArriveAt == "" || day(b.PrevArriveAt) != day(b.ArriveAt)
		return v, away, missed, newDay
	}
	v.Visits++
	v.PrevArriveAt, v.ArriveAt = b.ArriveAt, now.In(time.Local).Format(time.RFC3339)
	v.StageAtPrevArrive = b.StageAtArrive
	v.StageAtArrive = v.stage().Name
	if t, err := time.Parse(time.RFC3339, b.LastSeenAt); err == nil {
		away = int(now.Sub(t).Hours() / 24)
	}
	newDay = b.LastSeenAt == "" || day(b.LastSeenAt) != now.In(time.Local).Format("2006-01-02")
	return v, away, missed, newDay
}

// occasionOf is what the want has to greet them with at the visit now, if
// anything — the first that holds, in the policy's order.
func (b *wantBond) occasionOf(now time.Time) (wantOccasion, bool) {
	v, away, missed, newDay := b.arrival(now)
	if v.Visits <= 1 {
		return wantOccasion{"first", "はじめて会った"}, true
	}
	if v.StageAtPrevArrive != "" && v.StageAtPrevArrive != v.StageAtArrive {
		if fact, ok := wantOccasionStageFacts[v.StageAtArrive]; ok {
			return wantOccasion{"stage_" + v.StageAtArrive, fact}, true
		}
	}
	for _, m := range wantBondVisitMilestones {
		if v.Visits == m {
			return wantOccasion{fmt.Sprintf("visits_%d", m), fmt.Sprintf("来てくれたのが今日で%d回目", m)}, true
		}
	}
	// What happened since the visit before: named, told of while away.
	if m := v.momentSince("named"); m != nil {
		return wantOccasion{"named", fmt.Sprintf("名前を「%s」と付けてくれた", m.Detail["name"])}, true
	}
	if t := v.Told; t != nil {
		if at, err := time.Parse(time.RFC3339, t.At); err == nil && now.Sub(at) <= wantBondToldFor {
			return wantOccasion{"told_" + strings.Map(keepDigits, t.At), "来ていないあいだに、気になることを知らせておいた（" + toldGist(t.Detail["said"]) + "）"}, true
		}
	}
	if newDay {
		for _, k := range bondKeys(v.Unanswered) {
			return wantOccasion{"reask_" + k, "前に「" + k + "」のことを聞かれて、うまく答えられなかった"}, true
		}
	}
	if away >= 3 {
		bucket, fact := "3", "数日ぶりに来てくれた"
		switch {
		case away >= 30:
			bucket, fact = "30", "1か月以上ぶりに来てくれた"
		case away >= 7:
			bucket, fact = "7", "1週間以上ぶりに来てくれた"
		}
		key := "away_" + bucket
		// Unknown before the visit is counted: the greeting said then is the
		// one made ahead, which knows only the time apart.
		if missed > 0 {
			key += "_missed"
			fact += "。来ない間も、何度か調べておいた"
		}
		return wantOccasion{key, fact}, true
	}
	if newDay {
		if id, t := v.often(v.Next, wantBondNextOften, now); t != nil {
			return wantOccasion{"next_" + id, "いつもこのあと「" + t.Name + "」に行く"}, true
		}
		if k, t := v.often(v.Asked, wantBondAskedOften, now); t != nil {
			return wantOccasion{"asked_" + k, "よく「" + k + "」のことを聞いてくれる"}, true
		}
	}
	if newDay && v.stageAtLeast("friend") && len(v.Parts) > 0 {
		best, n := "", 0
		for _, p := range dayParts {
			if v.Parts[p.Name] > n {
				best, n = p.Name, v.Parts[p.Name]
			}
		}
		if best != "" && dayPart(now.In(time.Local)) == best {
			return wantOccasion{"usual_" + best, "いつもの" + best + "に来てくれた"}, true
		}
	}
	return wantOccasion{}, false
}

// momentSince is the moment kept by rule since the visit before this one.
func (b *wantBond) momentSince(rule string) *wantBondEvent {
	prev, err1 := time.Parse(time.RFC3339, b.PrevArriveAt)
	cur, err2 := time.Parse(time.RFC3339, b.ArriveAt)
	for i := range b.Moments {
		m := &b.Moments[i]
		at, err := time.Parse(time.RFC3339, m.At)
		if m.Rule != rule || err != nil || err2 != nil {
			continue
		}
		if (err1 != nil || at.After(prev)) && at.Before(cur) {
			return m
		}
	}
	return nil
}

// often is the most counted of a tally that is theirs (often enough, lately).
func (b *wantBond) often(m map[string]*wantBondTally, n int, now time.Time) (string, *wantBondTally) {
	best, bt := "", (*wantBondTally)(nil)
	for _, k := range bondKeys(m) {
		t := m[k]
		lt, err := time.Parse(time.RFC3339, t.LastAt)
		if t.Count < n || err != nil || now.Sub(lt) > wantBondForgetAfter {
			continue
		}
		if bt == nil || t.Count > bt.Count {
			best, bt = k, t
		}
	}
	return best, bt
}

func bondKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func keepDigits(r rune) rune {
	if r >= '0' && r <= '9' {
		return r
	}
	return -1
}

// toldGist is what was told, short: the words quoted, at most 30 runes.
func toldGist(said string) string {
	if i := strings.Index(said, "「"); i >= 0 {
		said = said[i+len("「"):]
		if j := strings.LastIndex(said, "」"); j >= 0 {
			said = said[:j]
		}
	}
	r := []rune(strings.TrimSpace(said))
	if len(r) > 30 {
		r = r[:30]
	}
	return string(r)
}

func (b *wantBond) stageAtLeast(name string) bool {
	at, want := -1, -1
	for i, x := range wantBondStages {
		if x.Name == b.stage().Name {
			at = i
		}
		if x.Name == name {
			want = i
		}
	}
	return want >= 0 && at >= want
}

// greeting is the word want has for character at the visit now — "" when
// it has no occasion, or its greeting is not made yet.
func (c *wantContextStore) greeting(wantID, character string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	wc := c.byWant[wantID]
	if wc == nil || wc.Characters[character] == nil {
		return ""
	}
	b := wc.Characters[character]
	occ, ok := b.occasionOf(c.now())
	if !ok {
		return ""
	}
	return b.Greetings[occ.Key]
}

// ── made ahead ─────────────────────────────────────────────────────────────

type greetJob struct{ want, character string }

type wantGreeter struct {
	s       *Server
	store   *wantContextStore
	jobs    chan greetJob
	mu      sync.Mutex
	pending map[greetJob]bool
	// generate is the model (generateText); a test's own.
	generate func(ctx context.Context, prompt string) (string, modelBy, error)
}

func newWantGreeter(s *Server, store *wantContextStore) *wantGreeter {
	return &wantGreeter{
		s: s, store: store,
		jobs:    make(chan greetJob, 256),
		pending: map[greetJob]bool{},
		generate: func(ctx context.Context, prompt string) (string, modelBy, error) {
			return generateText(ctx, prompt, true, greetDeviceWait)
		},
	}
}

// enqueue asks for want's greeting for character, once at a time; never
// blocks (a full queue drops it: the next sweep asks again).
func (g *wantGreeter) enqueue(want, character string) {
	if character == "" || character == storyUnknown || character == "robot" {
		return
	}
	j := greetJob{want, character}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending[j] {
		return
	}
	select {
	case g.jobs <- j:
		g.pending[j] = true
	default:
	}
}

func (g *wantGreeter) start() {
	go func() {
		for j := range g.jobs {
			g.make(j)
			g.mu.Lock()
			delete(g.pending, j)
			g.mu.Unlock()
		}
	}()
	go func() {
		time.Sleep(greetSweepFirst)
		for {
			g.sweep()
			time.Sleep(greetSweepEvery)
		}
	}()
}

// sweep asks for the greetings the wants on the board would need if each
// character they know came now and has none made.
func (g *wantGreeter) sweep() {
	onBoard := map[string]bool{}
	if g.s != nil && g.s.globalBuilder != nil {
		for _, w := range g.s.globalBuilder.GetWants() {
			if w != nil && !characterWantTypes[w.Metadata.Type] && !w.Metadata.IsSystemWant {
				onBoard[w.Metadata.ID] = true
			}
		}
	}
	var jobs []greetJob
	now := g.store.now()
	g.store.mu.Lock()
	g.store.loadLocked()
	for id, wc := range g.store.byWant {
		if !onBoard[id] {
			continue
		}
		for ch, b := range wc.Characters {
			if b.needsGreeting(now) {
				jobs = append(jobs, greetJob{id, ch})
			}
		}
	}
	g.store.mu.Unlock()
	for _, j := range jobs {
		g.enqueue(j.want, j.character)
	}
}

// aheadAt is when the greeting made now is for: the visit they are on, or
// else the next — once a step back on would no longer be this one.
func (b *wantBond) aheadAt(now time.Time) time.Time {
	if b.StandingSince != "" {
		return now
	}
	return now.Add(wantVisitGap + time.Minute)
}

// needsGreeting: an occasion now with no greeting made, and none failed lately.
func (b *wantBond) needsGreeting(now time.Time) bool {
	occ, ok := b.occasionOf(b.aheadAt(now))
	if !ok || b.Greetings[occ.Key] != "" {
		return false
	}
	if t, err := time.Parse(time.RFC3339, b.GreetTried[occ.Key]); err == nil && now.Sub(t) < greetRetry {
		return false
	}
	return true
}

// make makes the greeting job's want needs now, if it has none.
func (g *wantGreeter) make(j greetJob) {
	now := g.store.now()
	g.store.mu.Lock()
	g.store.loadLocked()
	wc := g.store.byWant[j.want]
	var b *wantBond
	if wc != nil {
		b = wc.Characters[j.character]
	}
	if b == nil || !b.needsGreeting(now) {
		g.store.mu.Unlock()
		return
	}
	occ, _ := b.occasionOf(b.aheadAt(now))
	typ := wc.Type
	g.store.mu.Unlock()

	prompt := g.prompt(typ, j.character, occ)
	ctx, cancel := context.WithTimeout(context.Background(), greetTimeout)
	start := time.Now()
	text, by, err := g.generate(ctx, prompt)
	cancel()
	took := time.Since(start).Round(time.Millisecond)
	words, ok := "", false
	if err == nil {
		words, ok = cleanGreeting(text, occ.Fact)
	}
	g.store.mu.Lock()
	if b := g.store.byWant[j.want].Characters[j.character]; b != nil {
		if ok {
			if b.Greetings == nil {
				b.Greetings = map[string]string{}
			}
			if strings.HasPrefix(occ.Key, "told_") {
				for k := range b.Greetings {
					if strings.HasPrefix(k, "told_") {
						delete(b.Greetings, k)
					}
				}
			}
			b.Greetings[occ.Key] = words
			delete(b.GreetTried, occ.Key)
		} else {
			if b.GreetTried == nil {
				b.GreetTried = map[string]string{}
			}
			b.GreetTried[occ.Key] = now.Format(time.RFC3339)
		}
		g.store.dirty[j.want] = true
	}
	g.store.mu.Unlock()
	if ok {
		log.Printf("[greet] %s → %s %s: %q (%v, %s)", j.want, j.character, occ.Key, words, took, by)
	} else {
		log.Printf("[greet] %s → %s %s: none (%v, %s) %q %v", j.want, j.character, occ.Key, took, by, text, err)
	}
}

// prompt is what the model is asked: the want's part and the occasion, and
// how a greeting is said — never the words.
func (g *wantGreeter) prompt(typ, character string, occ wantOccasion) string {
	role := typ
	if g.s != nil {
		if name := g.s.typeSpokenName(typ); name != "" {
			role = name
		}
	}
	who := "来てくれた人"
	if ch, ok := mywant.GetCharacter(character); ok && ch != nil && strings.TrimSpace(ch.Name) != "" {
		who = ch.Name
	}
	return fmt.Sprintf(`小さな「%s」の係として、%sに最初にかける一言を書いてください。
今日の特別なこと: %s
きまり: 特別なことを自分の言葉で、やさしい話し言葉で短く言う。30字以内。セリフの文だけを書き、説明や記号や引用符は書かない。`, role, who, occ.Fact)
}

// cleanGreeting is a model's answer as a greeting, or false when it is not
// one: too long, a copy of what it was told, the instructions said back.
func cleanGreeting(text, fact string) (string, bool) {
	t := strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " ")
	t = strings.Trim(t, " 「」『』\"'“”")
	if t == "" || utf8.RuneCountInString(t) > greetMax {
		return "", false
	}
	for _, said := range []string{"特別なこと", "きまり", "セリフ", "一言"} {
		if strings.Contains(t, said) {
			return "", false
		}
	}
	if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "・") {
		return "", false
	}
	bare := func(s string) string {
		return strings.Map(func(r rune) rune {
			if strings.ContainsRune(" 、。！？!?…「」", r) {
				return -1
			}
			return r
		}, s)
	}
	for _, part := range strings.Split(fact, "。") {
		// Said back whole (「今日から相棒になった」) is not a greeting; a short
		// fact said in its words (はじめて会ったね) is.
		if p := bare(part); utf8.RuneCountInString(p) >= 10 && strings.Contains(bare(t), p) {
			return "", false
		}
	}
	return t, true
}

// greetingSentence ends a greeting as a sentence, so the line after it reads
// as one of its own (おかえりなさい。 国分寺行き。).
func greetingSentence(g string) string {
	g = strings.TrimSpace(g)
	if g == "" || strings.ContainsAny(g[len(g)-1:], ".!?") {
		return g
	}
	for _, end := range []string{"。", "！", "？", "…", "♪"} {
		if strings.HasSuffix(g, end) {
			return g
		}
	}
	if g[0] < 0x80 { // a translation into a language written with periods
		return g + "."
	}
	return g + "。"
}
