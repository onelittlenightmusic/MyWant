package server

// told_items.go — what happened, kept as a row of its own, and read once told.
//
// A want's answer that adds items (a free golf slot; core Change "added",
// each item by its key) is a happening: it is kept in the log (R1) as one row
// per item, an event row (Kind "event") — its id worked out from the want and
// the item's key, so the same slot is the same row however often it is said.
// It is no notice: shown on no device, in no slot, in none of the log's lists.
//
// Many tell of it: the want itself (its murmur and notice), the robot (a
// question about what it heard), a character in charge of a theme (the
// caddie), the want's offer to whoever stands on it. Each row that tells of
// items names them (itemsLabel). When such a row reaches the person — heard
// near, answered, dismissed, opened — the event rows it names are read
// ("told", by whom, the row that told it linked); when the person comes to
// the want, all of its events are ("seen"); a theme's telling taken does the
// same. What offers or tells is only what is unread: once anybody has told
// them, it is over. A slot that comes after is a new row, unread.

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	ws "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
)

const (
	// eventKind: a row that is a happening, not a telling.
	eventKind = "event"
	// itemsLabel: a row's label naming the answer items it tells of (keys,
	// one per line); itemKeyLabel: an event row's own item.
	itemsLabel   = "items"
	itemKeyLabel = "item"
	// itemsOfLabel: the want whose items they are, when the row is another's
	// (the robot's question about what a want said).
	itemsOfLabel = "items_of"
	// itemsAtMost: a row names this many items at most.
	itemsAtMost = 20
	// relToldBy: an event row's link to the row that told it.
	relToldBy = "told_by"
)

// eventRowID is the event row of want's item key.
func eventRowID(wantID, key string) string {
	h := sha256.Sum256([]byte(wantID + "\x00" + key))
	return "event-" + hex.EncodeToString(h[:10])
}

// encodeItems is keys as a row's itemsLabel.
func encodeItems(keys []string) string {
	if len(keys) > itemsAtMost {
		keys = keys[:itemsAtMost]
	}
	return strings.Join(keys, "\n")
}

func decodeItems(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// addedItems is the items changes added.
func addedItems(changes []mywant.Change) []mywant.ChangeItem {
	var out []mywant.ChangeItem
	for _, c := range changes {
		if c.Kind != mywant.ChangeAdded {
			continue
		}
		for _, it := range c.Items {
			if it.Key != "" {
				out = append(out, it)
			}
		}
	}
	return out
}

// addedKeys is the keys of the items changes added.
func addedKeys(changes []mywant.Change) []string {
	var out []string
	for _, it := range addedItems(changes) {
		out = append(out, it.Key)
	}
	return out
}

// takenIn: a reading of a row that means it reached the person.
func takenIn(how string) bool {
	switch how {
	case "", "shown", "superseded", offerLeft:
		return false
	}
	return true
}

// noteEvents keeps an event row for each item w's answer out added — once:
// an item said again is the same row, left as it is.
func (n *NotificationStore) noteEvents(w *mywant.Want, out mywant.ResultHistoryEntry, trace string) {
	items := addedItems(out.Change)
	if n == nil || w == nil || len(items) == 0 {
		return
	}
	if len(items) > itemsAtMost {
		items = items[:itemsAtMost]
	}
	at := out.Timestamp
	if at.IsZero() {
		at = time.Now()
	}
	_ = n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		var idx []int
		for _, it := range items {
			id := eventRowID(w.Metadata.ID, it.Key)
			if entryAt(entries, id) >= 0 {
				continue
			}
			labels := map[string]string{"want_id": w.Metadata.ID, "want_type": w.Metadata.Type, itemKeyLabel: it.Key}
			for k, v := range it.Labels {
				labels[k] = v
			}
			if out.ID != "" {
				labels["output_id"] = out.ID
			}
			entries = append(entries, NotificationEntry{ID: id, At: at.Format(time.RFC3339), Kind: eventKind,
				Message: eventWords(it), TargetType: "want", TargetID: w.Metadata.ID, Labels: labels, Trace: trace})
			idx = append(idx, len(entries)-1)
		}
		return entries, idx
	})
}

// noteEvent keeps one happening of a want that is not an item of its answer
// — a time gone by, an answer that names no items — as an event row, once;
// what tells of it reads it as an item's is read.
func (n *NotificationStore) noteEvent(wantID, wantType, key, words string) {
	if n == nil || wantID == "" || key == "" {
		return
	}
	_ = n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		id := eventRowID(wantID, key)
		if entryAt(entries, id) >= 0 {
			return entries, nil
		}
		entries = append(entries, NotificationEntry{ID: id, At: time.Now().Format(time.RFC3339), Kind: eventKind,
			Message: words, TargetType: "want", TargetID: wantID,
			Labels: map[string]string{"want_id": wantID, "want_type": wantType, itemKeyLabel: key}})
		return entries, []int{len(entries) - 1}
	})
}

// Keys of the happenings noteEvent keeps.
func passedEventKey(t time.Time) string { return "passed:" + t.Format(time.RFC3339) }
func answerEventKey(id string) string   { return "answer:" + id }

// eventWords is an item in a few words: where and when, as its labels say.
func eventWords(it mywant.ChangeItem) string {
	var p []string
	for _, k := range []string{mywant.MurmurLabelPlace, mywant.MurmurLabelTime} {
		if v := it.Labels[k]; v != "" {
			p = append(p, v)
		}
	}
	if len(p) == 0 {
		return it.Key
	}
	return strings.Join(p, " ")
}

// readEvents reads want's event rows — those of keys, or all of them when
// keys is nil — the way how, by who, told by the row by ("" when seen).
// Only the unread ones change.
func (n *NotificationStore) readEvents(wantID string, keys []string, how string, who rowReader, by string) int {
	if n == nil || wantID == "" {
		return 0
	}
	at := time.Now().Format(time.RFC3339)
	who.How, who.At = how, at
	want := map[string]bool{}
	for _, k := range keys {
		want[eventRowID(wantID, k)] = true
	}
	count := 0
	_ = n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		var idx []int
		for i := range entries {
			e := &entries[i]
			if e.Kind != eventKind || e.TargetID != wantID || (keys != nil && !want[e.ID]) || e.FirstRead() != "" {
				continue
			}
			noteReadOn(e, how, at)
			e.Readers = append(append([]rowReader(nil), e.Readers...), who)
			if by != "" {
				addLinks(e, []rowLink{{Rel: relToldBy, Kind: "row", ID: by}})
			}
			idx = append(idx, i)
		}
		count = len(idx)
		return entries, idx
	})
	return count
}

// unreadEvents is want's event rows not read yet, from within the last
// `within` (0: any), newest first; tracked says whether it has any at all —
// a want with none is judged otherwise.
func (n *NotificationStore) unreadEvents(wantID string, within time.Duration) (keys []string, tracked bool) {
	if n == nil {
		return nil, false
	}
	n.eachRow(func(e *NotificationEntry) bool {
		if e.Kind != eventKind || e.TargetID != wantID {
			return true
		}
		tracked = true
		if eventOver(e) {
			return true
		}
		if within > 0 {
			if t, err := time.Parse(time.RFC3339, e.At); err == nil && time.Since(t) > within {
				return true
			}
		}
		keys = append([]string{e.Labels[itemKeyLabel]}, keys...)
		return true
	})
	return keys, tracked
}

// eventRead: want's item has been told (or the event is unknown).
func (n *NotificationStore) eventRead(wantID, key string) bool {
	if n == nil {
		return false
	}
	read := false
	id := eventRowID(wantID, key)
	n.eachRow(func(e *NotificationEntry) bool {
		if e.ID == id {
			read = eventOver(e)
			return false
		}
		return true
	})
	return read
}

// eventOver: nothing more to tell of it — it has been told, or the time it
// is of (its item's time label, a slot's day and hour) has gone by.
func eventOver(e *NotificationEntry) bool {
	if e.FirstRead() != "" {
		return true
	}
	if at := e.Labels[mywant.MurmurLabelTime]; at != "" {
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05"} {
			if t, err := time.ParseInLocation(layout, at, time.Local); err == nil {
				return t.Before(time.Now())
			}
		}
	}
	return false
}

// rowWantID is the want a row is of.
func rowWantID(e NotificationEntry) string {
	if e.Notice != nil && e.Notice.WantID != "" {
		return e.Notice.WantID
	}
	if e.TargetType == "want" && e.TargetID != "" {
		return e.TargetID
	}
	if id := e.Labels["want_id"]; id != "" {
		return id
	}
	return e.Labels["from_want_id"]
}

// toldOn is a row written: one naming items that has reached the person
// reads the event rows it names (from the log's OnChange; apart, the log is
// written again).
func toldOn(e NotificationEntry) {
	if e.Kind == eventKind || e.Labels[itemsLabel] == "" {
		return
	}
	how := ""
	for h := range e.Reads {
		if takenIn(h) {
			how = h
		}
	}
	if how == "" && e.Kind == "alert" && e.Read {
		how = e.FirstRead()
	}
	if how == "" && e.Ask != nil && e.Ask.State == askDone {
		how = "answered"
	}
	if how == "" {
		return
	}
	var who rowReader
	if len(e.Readers) > 0 {
		who = e.Readers[len(e.Readers)-1]
	}
	who.Device = strings.TrimSpace(who.Device)
	wantID, keys, id := rowWantID(e), decodeItems(e.Labels[itemsLabel]), e.ID
	if of := e.Labels[itemsOfLabel]; of != "" {
		wantID = of
	}
	go noticeStore().readEvents(wantID, keys, "told", who, id)
}

// seenEvents: a person opening a want has seen what it found:
// its events are read ("seen"). Apart from the story's lock.
func seenEvents(ev ws.StoryEvent) {
	// Opened or spread out, not stepped on: standing there is when the want
	// tells them what is new (want_suggest.go), not having seen it.
	switch ev.Kind {
	case ws.StoryKindWantOpen, ws.StoryKindWantExpand:
	default:
		return
	}
	if ev.To == nil || ev.To.Kind != "want" || ev.To.ID == "" || !themeListener(ev.Character) {
		return
	}
	go noticeStore().readEvents(ev.To.ID, nil, "seen", rowReader{Character: ev.Character, Device: ev.Device}, "")
}

// toldOfWant: what want said at `said` (RFC3339) has reached the person since
// — its items all told (event rows read or gone by), or, for a want whose
// answers name none, one of its rows taken in after it was said.
func toldOfWant(wantID, said string) bool {
	n := noticeStore()
	if fresh, tracked := n.unreadEvents(wantID, 0); tracked {
		return len(fresh) == 0
	}
	since, err := time.Parse(time.RFC3339, said)
	if err != nil {
		return false
	}
	told := false
	n.eachRow(func(e *NotificationEntry) bool {
		if e.Kind == eventKind || rowWantID(*e) != wantID {
			return true
		}
		for how, at := range e.Reads {
			if t, err := time.Parse(time.RFC3339, at); err == nil && takenIn(how) && !t.Before(since) {
				told = true
				return false
			}
		}
		return true
	})
	return told
}
