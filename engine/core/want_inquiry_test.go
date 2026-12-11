package mywant

import "testing"

func golfWant() *Want {
	w := &Want{Metadata: Metadata{ID: "g1", Name: "golf", Type: "smartgolf_check_reserved"}}
	w.WantTypeDefinition = &WantTypeDefinition{Capabilities: []WantCapabilityDef{
		{Name: "rounds", Description: "past rounds", Reads: []string{"answers"}},
		{Name: "reservations", Description: "upcoming", Returns: &WantCapabilityReturns{
			From: "reservations",
			Key:  "datetime_rfc3339",
			Labels: map[string]string{
				"time": "datetime_rfc3339", "place": "store",
				"title": "ゴルフ {store} {room}", "url": "url",
			},
		}},
	}}
	return w
}

func TestInquire(t *testing.T) {
	w := golfWant()
	// Kept typed, as a fetchFrom field may be.
	w.StoreState("reservations", []map[string]any{
		{"datetime_rfc3339": "2026-12-14T09:00:00+09:00", "store": "北新宿店", "room": "Room01", "url": "https://x/1"},
		{"datetime_rfc3339": "2026-12-20T10:00:00+09:00", "store": "", "room": "Room02"},
	})
	got, err := Inquire(w, "reservations")
	if err != nil {
		t.Fatal(err)
	}
	if got.Capability != "reservations" || len(got.Items) != 2 {
		t.Fatalf("got %+v", got)
	}
	a := got.Items[0]
	if a.Key != "2026-12-14T09:00:00+09:00" || a.Labels["title"] != "ゴルフ 北新宿店 Room01" ||
		a.Labels["place"] != "北新宿店" || a.Labels["url"] != "https://x/1" || a.Labels["time"] != "2026-12-14T09:00:00+09:00" {
		t.Fatalf("first %+v", a)
	}
	// A field empty is left out of the words, not left as a gap.
	b := got.Items[1]
	if b.Labels["title"] != "ゴルフ Room02" {
		t.Fatalf("second title %q", b.Labels["title"])
	}
	// A store already in the room is not said twice.
	if got := returnedLabels(*golfWant().WantTypeDefinition.Capabilities[1].Returns, map[string]any{"store": "北新宿店", "room": "北新宿店/両打席予約(Room02)"}); got["title"] != "ゴルフ 北新宿店/両打席予約(Room02)" {
		t.Fatalf("title %q", got["title"])
	}
	// Every field empty: no title at all, not "ゴルフ".
	if got := returnedLabels(*golfWant().WantTypeDefinition.Capabilities[1].Returns, map[string]any{"datetime_rfc3339": "2026-12-14T09:00:00+09:00"}); got["title"] != "" {
		t.Fatalf("title of nothing %q", got["title"])
	}
	if b.Labels["place"] != "" {
		t.Fatalf("second place %q (store empty, not room)", b.Labels["place"])
	}

	// Only the one that returns data; one in words is not asked so.
	if _, err := Inquire(w, "rounds"); err == nil {
		t.Fatal("a capability answered in words was asked for data")
	}
	// Empty: the only one that returns.
	if got, err := Inquire(w, ""); err != nil || got.Capability != "reservations" {
		t.Fatalf("default %v %v", got, err)
	}
}

func TestInquireEmptyAndOne(t *testing.T) {
	w := golfWant()
	got, err := Inquire(w, "reservations")
	if err != nil || got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("nothing kept: %+v %v", got, err)
	}
	w.StoreState("reservations", map[string]any{"datetime_rfc3339": "2026-12-14T09:00:00+09:00", "store": "北新宿店"})
	if got, _ := Inquire(w, "reservations"); len(got.Items) != 1 {
		t.Fatalf("one item: %+v", got.Items)
	}
}

func TestGivesLabels(t *testing.T) {
	r := *golfWant().WantTypeDefinition.Capabilities[1].Returns
	if !GivesLabels(r, []string{"time"}) || !GivesLabels(r, []string{"time", "title"}) || GivesLabels(r, []string{"end"}) {
		t.Fatal("declared labels")
	}
	// None declared: time and place, off the items.
	if !GivesLabels(WantCapabilityReturns{From: "x"}, []string{"time", "place"}) {
		t.Fatal("default labels")
	}
}

func TestAnswersOn(t *testing.T) {
	w := golfWant()
	w.StoreState("reservations", []any{map[string]any{"datetime_rfc3339": "2026-12-14T09:00:00+09:00"}})
	// Unset: every one to the wants, none to the outside.
	if !AnswersOn(w, "reservations", AnswerWant) || AnswersOn(w, "reservations", AnswerOutside) {
		t.Fatal("default")
	}
	list := func(xs ...string) *[]string { return &xs }
	w.Spec.Answer = &AnswerSpec{Want: list("rounds"), Outside: list("reservations")}
	// Answered to the outside is answered to the wants too.
	if !AnswersOn(w, "reservations", AnswerWant) || !AnswersOn(w, "reservations", AnswerOutside) || AnswersOn(w, "rounds", AnswerOutside) {
		t.Fatal("outside within want")
	}
	w.Spec.Answer = &AnswerSpec{Want: list()}
	if AnswersOn(w, "reservations", AnswerWant) {
		t.Fatal("none to the wants")
	}
	if _, err := Inquire(w, "reservations"); err == nil {
		t.Fatal("asked what it does not answer")
	}
	w.Spec.Answer = &AnswerSpec{Want: list("reservations")}
	if _, err := InquireAs(w, "reservations", AnswerOutside); err == nil {
		t.Fatal("the outside asked what is answered to the wants only")
	}
	if _, err := Inquire(w, "reservations"); err != nil {
		t.Fatal(err)
	}
}
