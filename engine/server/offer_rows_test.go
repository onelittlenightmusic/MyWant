package server

import (
	"testing"

	mywant "mywant/engine/core"
)

func offerRecord(id, want, capability, text string) noticeRecord {
	return noticeRecord{ID: id, WantID: want, Want: want, Text: text, Moment: "visitor-offer", Hearers: []string{"me"},
		Labels: map[string]string{"reason": "visitor-offer", "character": "me", "capability": capability, "offer": id}}
}

// An offer of the same origin takes the place of the one before it in the
// heard slot; one of another capability or want stays beside it.
func TestOfferSupersedesTheSameOrigin(t *testing.T) {
	s := slotTestServer(t)
	_ = noticeStore().tellOffer(offerRecord("o1", "golf", "goto", "22:00 が空いてる"))
	_ = noticeStore().tellOffer(offerRecord("o2", "golf", "restart", "もう一度探す？"))
	_ = noticeStore().tellOffer(offerRecord("o3", "golf", "goto", "11:00 が空いてる"))
	if rowOf("o1").FirstRead() != offerSuperseded || !unread(ptr(rowOf("o2"))) || !unread(ptr(rowOf("o3"))) {
		t.Fatalf("o1 %v o2 %v o3 %v", rowOf("o1").Reads, rowOf("o2").Reads, rowOf("o3").Reads)
	}
	n, ok := s.composeSlot("heard:me")
	if !ok || len(n.Lines) != 2 || n.ID != "o3" {
		t.Fatalf("slot %+v", n)
	}
}

// What was kept before: of each origin only the newest stays unread.
func TestSupersedeOffersOnStart(t *testing.T) {
	slotTestServer(t)
	for _, r := range []noticeRecord{offerRecord("a1", "golf", "goto", "1"), offerRecord("a2", "golf", "goto", "2"),
		offerRecord("b1", "mail", "goto", "3"), offerRecord("a3", "golf", "goto", "4")} {
		noteNotice(r)
	}
	if got := noticeStore().supersedeOffers(); got != 2 {
		t.Fatalf("superseded %d", got)
	}
	if !unread(ptr(rowOf("a3"))) || !unread(ptr(rowOf("b1"))) || unread(ptr(rowOf("a1"))) || unread(ptr(rowOf("a2"))) {
		t.Fatal("wrong ones kept")
	}
	if noticeStore().supersedeOffers() != 0 {
		t.Fatal("not once")
	}
}

func ptr(e NotificationEntry) *NotificationEntry { return &e }

// Its offers end when the visitor goes out of hearing of the want (the
// shared reach, hearingCells — five cells), not as they step off it.
func TestOffersEndOutOfHearing(t *testing.T) {
	slotTestServer(t)
	resetButtonOccupancy()
	was := wantSuggests
	wantSuggests = &wantSuggester{}
	t.Cleanup(func() { wantSuggests = was })
	_ = noticeStore().tellOffer(offerRecord("g1", "golf", "goto", "空いてる"))
	all := []*mywant.Want{wantAt("golf", "smartgolf", 10, 10)}
	walk := func(x, y float64) {
		applyIntersections(nil, mover{moverCharacter, "me"}, x, y, all, isButtonType)
	}
	walk(10, 10) // on it
	walk(13, 13) // off it, about 4.2 cells: still near
	if !unread(ptr(rowOf("g1"))) {
		t.Fatal("ended within hearing")
	}
	walk(14, 14) // about 5.7 cells: out of hearing
	if rowOf("g1").FirstRead() != offerLeft {
		t.Fatalf("not ended out of hearing: %v", rowOf("g1").Reads)
	}
}

// Stepped off a want, its offers to them end; another's, or another want's,
// stay.
func TestOffersEndWhenTheVisitorLeaves(t *testing.T) {
	s := slotTestServer(t)
	_ = noticeStore().tellOffer(offerRecord("g1", "golf", "goto", "空いてる"))
	_ = noticeStore().tellOffer(offerRecord("m1", "mail", "mark_all_read", "未読がある"))
	got := slotEvents(t, func() {
		g := &wantSuggester{}
		g.endOffersOf(suggestKey{"golf", "me"})
	})
	if rowOf("g1").FirstRead() != offerLeft || !unread(ptr(rowOf("m1"))) {
		t.Fatalf("g1 %v m1 %v", rowOf("g1").Reads, rowOf("m1").Reads)
	}
	if len(got) != 1 || got[0].n.ID != "m1" || len(got[0].n.Lines) != 1 {
		t.Fatalf("slot after leaving %+v", got)
	}
	if n, _ := s.composeSlot("heard:me"); n.ID != "m1" {
		t.Fatal("left offer still in the slot")
	}
}
