package server

// offer_rows.go — a want's offer to its visitor (want_suggest.go) takes the
// place of the one before it of the same origin: the same want, to the same
// character, of the same capability. Its words may differ (the slot it found
// now, the time): it is the same offer said again. The one before is kept
// read as "superseded" — it leaves the heard slot, and only the newest stays
// to be answered.
//
// The origin is the offer's own labels, set by rule (want_suggest.go): no
// model judges whether two are alike.

import (
	"strings"
	"time"
)

const offerSuperseded = "superseded"

// offerOrigin is a row's offer origin, or "" when it is not an offer.
func offerOrigin(e *NotificationEntry) string {
	if e.Labels["reason"] != "visitor-offer" {
		return ""
	}
	want := ""
	if e.Notice != nil {
		want = e.Notice.WantID
	}
	return strings.Join([]string{want, e.Labels["character"], e.Labels["capability"]}, "|")
}

// tellOffer keeps an offer told, and the earlier unread ones of its origin
// superseded — in one write, so its slot is made once.
func (n *NotificationStore) tellOffer(r noticeRecord) error {
	if r.At == "" {
		r.At = time.Now().Format(time.RFC3339)
	}
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		i := entryAt(entries, r.ID)
		entries = tellInto(entries, i, r)
		if i < 0 {
			i = len(entries) - 1
		}
		idx := []int{i}
		origin := offerOrigin(&entries[i])
		for j := range entries {
			if j != i && origin != "" && offerOrigin(&entries[j]) == origin && unread(&entries[j]) &&
				noteReadOn(&entries[j], offerSuperseded, r.At) {
				idx = append(idx, j)
			}
		}
		return entries, idx
	})
}

// supersedeOffers keeps, of each origin, only its newest unread offer: what
// was kept before offers took each other's place (on start).
func (n *NotificationStore) supersedeOffers() int {
	at := time.Now().Format(time.RFC3339)
	count := 0
	_ = n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		seen := map[string]bool{}
		var idx []int
		for j := len(entries) - 1; j >= 0; j-- {
			origin := offerOrigin(&entries[j])
			if origin == "" || !unread(&entries[j]) {
				continue
			}
			if !seen[origin] {
				seen[origin] = true
				continue
			}
			if noteReadOn(&entries[j], offerSuperseded, at) {
				idx = append(idx, j)
			}
		}
		count = len(idx)
		return entries, idx
	})
	return count
}

const offerLeft = "left"

// endOffers keeps read as "left" the unread offers that end: a want's to a
// visitor who stepped off it — its buttons went with them (want_suggest.go).
func (n *NotificationStore) endOffers(ends func(want, character string) bool, cause ...rowLink) int {
	at := time.Now().Format(time.RFC3339)
	count := 0
	_ = n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		var idx []int
		for j := range entries {
			e := &entries[j]
			if offerOrigin(e) == "" || !unread(e) || e.Notice == nil || !ends(e.Notice.WantID, e.Labels["character"]) {
				continue
			}
			if noteReadOn(e, offerLeft, at) {
				addLinks(e, cause) // why it ended: the neighborhood's go (neighborhood.go)
				idx = append(idx, j)
			}
		}
		count = len(idx)
		return entries, idx
	})
	return count
}

// offerReply is the offer's i-th reply as the robot words it (robotYesNo):
// 0 takes it, 1 lets it go.
func offerReply(i int) string {
	if i < len(robotYesNo) {
		return robotYesNo[i]
	}
	return []string{"はい", "いいえ"}[i]
}

func firstOf(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}

// answerRow keeps a row answered: how (who.How), when, by whom on which
// device, and the reply (its "answer" label) — in one write.
func (n *NotificationStore) answerRow(id, answer string, who rowReader) error {
	if who.At == "" {
		who.At = time.Now().Format(time.RFC3339)
	}
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		i := entryAt(entries, id)
		if i < 0 {
			return entries, nil
		}
		e := &entries[i]
		if answer != "" {
			labels := make(map[string]string, len(e.Labels)+1)
			for k, v := range e.Labels {
				labels[k] = v
			}
			labels["answer"] = answer
			e.Labels = labels
		}
		noteReadOn(e, who.How, who.At)
		if who.Device != "" || who.Character != "" {
			e.Readers = append(append([]rowReader(nil), e.Readers...), who)
		}
		return entries, []int{i}
	})
}

// hasOffers: the want has unread offers to the character.
func (n *NotificationStore) hasOffers(want, character string) bool {
	found := false
	n.eachRow(func(e *NotificationEntry) bool {
		found = offerOrigin(e) != "" && unread(e) && e.Notice != nil && e.Notice.WantID == want && e.Labels["character"] == character
		return !found
	})
	return found
}
