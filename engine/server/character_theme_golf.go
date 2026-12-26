package server

// character_theme_golf.go — the golf caddie's rule (character_theme.go): from
// the reservations and the open slots on the board, what is worth telling.
//
//	soon   a reservation within golfSoon
//	usual  none to come, the last round golfAway ago or more, and a slot open
//	       at their usual store at an hour they go: read off the rounds kept
//
// Slots seen longer than golfSlotsGood ago are not told of — they go fast —
// and when what is told was seen is said with it once golfSayWhen has passed.

import (
	"fmt"
	"time"

	mywant "mywant/engine/core"
)

const (
	golfReservedType = "smartgolf_check_reserved"
	golfSlotsType    = "smartgolf_list_available"

	golfSoon      = 24 * time.Hour
	golfAway      = 7 * 24 * time.Hour
	golfSlotsGood = 12 * time.Hour
	// golfReservedGood: "no reservation" seen longer ago is not known now.
	golfReservedGood = 3 * 24 * time.Hour
	golfSayWhen      = time.Hour
	// golfLead: a slot sooner than this cannot be got to.
	golfLead = 90 * time.Minute
	// golfUsualHour: how far from an hour they went at is still that hour.
	golfUsualHour = time.Hour
)

type golfRound struct {
	At    time.Time
	Store string
}

// golfKnown is what the wants know.
type golfKnown struct {
	Rounds    []golfRound // reservations kept, past and to come
	Reserved  bool        // a reservation stands, as of CheckedAt
	Next      golfRound
	CheckedAt time.Time
	Slots     []golfRound
	SlotsAt   time.Time
	// The wants they were read off.
	ReservedID, SlotsID string
}

func golfTheme(s *Server, person string, now time.Time) (themeWord, bool) {
	return golfWord(s.golfKnownFor(person), now)
}

func golfWord(k golfKnown, now time.Time) (themeWord, bool) {
	if k.Reserved && k.Next.At.After(now) {
		if k.Next.At.Sub(now) > golfSoon {
			return themeWord{}, false
		}
		return themeWord{Kind: "soon", Until: k.Next.At, WantID: k.ReservedID, Yes: "予約を見る", Later: "あとで",
			Next: fmt.Sprintf("%sの予約です。詳しく見ますか？", golfWhen(k.Next.At, now)), Key: "soon " + k.Next.At.Format(time.RFC3339) + " " + k.Next.Store,
			Text: fmt.Sprintf("ゴルフは%s、%sです%s", golfWhen(k.Next.At, now), k.Next.Store, golfAsOf(k.CheckedAt, now))}, true
	}
	if now.Sub(k.CheckedAt) > golfReservedGood || now.Sub(k.SlotsAt) > golfSlotsGood {
		return themeWord{}, false
	}
	var last time.Time
	stores := map[string]int{}
	usual := ""
	for _, r := range k.Rounds {
		if r.At.After(now) {
			continue
		}
		if r.At.After(last) {
			last = r.At
		}
		stores[r.Store]++
		if usual == "" || stores[r.Store] > stores[usual] {
			usual = r.Store
		}
	}
	if usual == "" || now.Sub(last) < golfAway {
		return themeWord{}, false
	}
	var best golfRound
	for _, slot := range k.Slots {
		if slot.Store != usual || slot.At.Sub(now) < golfLead || !golfUsual(k.Rounds, slot.At, now) {
			continue
		}
		if best.At.IsZero() || slot.At.Before(best.At) {
			best = slot
		}
	}
	if best.At.IsZero() {
		return themeWord{}, false
	}
	return themeWord{Kind: "usual", Until: best.At.Add(-golfLead), WantID: k.SlotsID, Yes: "空きを見る", Later: "あとで",
		Next: fmt.Sprintf("%sの枠です。空きを見ますか？", golfWhen(best.At, now)), Key: "usual " + best.At.Format(time.DateOnly) + " " + usual,
		Text: fmt.Sprintf("前のゴルフから%d日。いつもの%s、%sが空いています%s",
			golfDays(last, now), usual, golfWhen(best.At, now), golfAsOf(k.SlotsAt, now))}, true
}

// golfUsual: they went at about that hour, on that kind of day (a weekend's
// or a weekday's).
func golfUsual(rounds []golfRound, at, now time.Time) bool {
	weekend := func(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }
	hour := func(t time.Time) time.Duration {
		return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute
	}
	for _, r := range rounds {
		if r.At.Before(now) && weekend(r.At) == weekend(at) && (hour(r.At)-hour(at)).Abs() <= golfUsualHour {
			return true
		}
	}
	return false
}

// golfDays is how many calendar days apart two times are.
func golfDays(from, to time.Time) int {
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	return int(day(to).Sub(day(from)).Hours() / 24)
}

func golfWhen(at, now time.Time) string {
	day := at.Format("1/2")
	switch golfDays(now, at) {
	case 0:
		day = "今日"
	case 1:
		day = "明日"
	}
	return day + at.Format("15:04")
}

func golfAsOf(seen, now time.Time) string {
	if now.Sub(seen) < golfSayWhen {
		return "。"
	}
	day := ""
	if golfDays(seen, now) > 0 {
		day = seen.Format("1/2 ")
	}
	return "（" + day + seen.Format("15:04") + "の時点）。"
}

// golfKnownFor reads the golf wants on the board that are person's — or
// nobody's — as they stand.
func (s *Server) golfKnownFor(person string) golfKnown {
	var k golfKnown
	if s.globalBuilder == nil {
		return k
	}
	for _, w := range s.globalBuilder.GetWants() {
		labels := w.GetLabels()
		if owner := labels[wantLabelOwnerCharacter]; labels[robotArchived] == "true" || (owner != "" && owner != person) {
			continue
		}
		switch w.Metadata.Type {
		case golfReservedType:
			k.CheckedAt, _ = time.ParseInLocation("2006-01-02 15:04", mywant.GetCurrent(w, "checked_at", ""), time.Local)
			k.ReservedID = w.Metadata.ID
			k.Reserved = mywant.GetCurrent(w, "is_reserved", false)
			k.Next = golfRound{At: golfTime(mywant.GetCurrent(w, "next_datetime_rfc3339", "")), Store: mywant.GetCurrent(w, "next_store", "")}
			for _, e := range w.ResultHistoryEntries() {
				if r, ok := golfRoundOf(e.Result, "datetime_rfc3339"); ok {
					k.Rounds = append(k.Rounds, r)
				}
			}
		case golfSlotsType:
			k.SlotsID = w.Metadata.ID
			k.Slots, k.SlotsAt = golfSlots(w.ResultHistoryEntries())
		}
	}
	return k
}

// golfSlots is the slots last found, and when: an answer read back at a
// restart is recorded again, so the first of the same ones in a row.
func golfSlots(entries []mywant.ResultHistoryEntry) ([]golfRound, time.Time) {
	var slots []golfRound
	var at time.Time
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Status == "failed" {
			continue
		}
		var those []golfRound
		list, _ := entries[i].Result.([]any)
		for _, v := range list {
			m, _ := v.(map[string]any)
			t, err := time.ParseInLocation("2006-01-02 15:04", fmt.Sprintf("%v %v", m["date"], m["time"]), time.Local)
			store, _ := m["store"].(string)
			if err == nil && store != "" {
				those = append(those, golfRound{At: t, Store: store})
			}
		}
		if at.IsZero() {
			slots, at = those, entries[i].Timestamp
			continue
		}
		if !sameRounds(slots, those) {
			break
		}
		at = entries[i].Timestamp
	}
	return slots, at
}

func sameRounds(a, b []golfRound) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Store != b[i].Store || !a[i].At.Equal(b[i].At) {
			return false
		}
	}
	return true
}

func golfRoundOf(v any, at string) (golfRound, bool) {
	m, _ := v.(map[string]any)
	t, _ := m[at].(string)
	store, _ := m["store"].(string)
	r := golfRound{At: golfTime(t), Store: store}
	return r, !r.At.IsZero() && store != ""
}

func golfTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}
	}
	return t.In(time.Local)
}
