package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	mywant "mywant/engine/core"
)

// maxNotifications caps the on-disk notice log. Oldest entries are dropped first.
const maxNotifications = 500

// noticeResultMax: an alert's answer larger than this (as JSON) is kept in the
// notice by its id only, the answer itself left to the want's own history,
// which keeps it under the same id. The whole log is written again for every
// notice, and a few large answers made most of it: twenty-five of
// smartgolf-available's, about 93KB each, were 2.3MB of a 3.1MB log
// (2026-11-17). Nothing reads a notice's answer but its id
// (UnreadWantOutputs).
const noticeResultMax = 8 << 10

// slimOutput is the notice's answer with a large result let go (noticeResultMax).
func slimOutput(out *mywant.ResultHistoryEntry) *mywant.ResultHistoryEntry {
	if out == nil || out.Result == nil {
		return out
	}
	if b, err := json.Marshal(out.Result); err == nil && len(b) <= noticeResultMax {
		return out
	}
	slim := *out
	slim.Result = nil
	return &slim
}

// NotificationEntry is one notice the GUI spoke through the robot's bubble.
//
// Every transient message the web UI shows the user goes through one client-side
// call (robotStore.notify), which posts here — so this log is the record of what
// the user was actually told, including the failures a console.error would have
// kept to itself. Distinct from RobotLogEntry, which records robot *commands*
// issued from the CLI; a notice is raised by the browser about its own state.
type NotificationEntry struct {
	ID      string `json:"id"      yaml:"id"`
	At      string `json:"at"      yaml:"at"`      // RFC3339 timestamp
	Message string `json:"message" yaml:"message"` // exactly what the bubble said

	// Mood is how a want's alert feels, when its type's voice said it
	// (mywant.WantNewsVoice): the same moods the tile's own line has.
	Mood string `json:"mood,omitempty" yaml:"mood,omitempty"`

	// Where the bubble pointed, when it pointed at something (same
	// data-robot-target vocabulary the robot commands use).
	TargetType string `json:"targetType,omitempty" yaml:"targetType,omitempty"`
	TargetID   string `json:"targetId,omitempty"   yaml:"targetId,omitempty"`

	// Client context, so a notice raised on someone else's device is still
	// legible here: the SPA route it was raised on, and who was looking.
	Route       string `json:"route,omitempty"       yaml:"route,omitempty"`
	CharacterID string `json:"characterId,omitempty" yaml:"characterId,omitempty"`

	// Kind separates a deliberate per-want alert ("alert") — one that raises a
	// badge on the want's tile until the want is opened — from the transient
	// robot-bubble log ("" / legacy). Read is only meaningful for "alert".
	Kind string `json:"kind,omitempty" yaml:"kind,omitempty"`
	Read bool   `json:"read,omitempty" yaml:"read,omitempty"`
	// ReadBy: how it was read — "near" for its words said in full near the
	// person on the board (not opened: not what Laya counts as the notice
	// having been news, robot_initiative_learn.go); empty for opened.
	ReadBy string `json:"readBy,omitempty" yaml:"readBy,omitempty"`

	// Output is the answer this alert announces, when it announces one — the
	// very entry the want's history keeps (see mywant.OnWantOutput), not a
	// description of it. Message is only that answer said in a sentence, for a
	// push notification that cannot draw one.
	Output *mywant.ResultHistoryEntry `json:"output,omitempty" yaml:"output,omitempty"`

	// Labels: what a murmur is about and why it was said, in set words —
	// time, place (core MurmurLabel*), reason ("timing" | "heard"), and for
	// a timing its event (timings, trigger, condition, output_id), for an
	// answer heard the murmur it answers (reply_to, from_want_id).
	Labels map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
}

// NotificationStore appends notices to ~/.mywant/notifications.yaml.
// Mirrors ThingEventStore: load-modify-save under a mutex, newest last on disk,
// readers reverse for most-recent-first. Thread-safe.
//
// The log runs to maxNotifications entries — hundreds of KB of YAML — and the
// board asks for its unread counts on every poll, so what was last read or
// written is kept beside the file's stamp (fileStamp) and parsed again only
// when the file changes.
type NotificationStore struct {
	path string
	mu   sync.Mutex

	cached []NotificationEntry
	stamp  fileStamp

	// table keeps them, a row each, in ~/.mywant/state.db (core
	// memory_db.go): a notice or a read writes the rows that changed, not
	// the whole log (1.8MB) as notifications.yaml did. Nil until opened, or
	// when it could not be: then the file, as before.
	table  *mywant.KeptTable
	opened bool
}

func newNotificationStore() *NotificationStore {
	home, _ := os.UserHomeDir()
	return &NotificationStore{path: filepath.Join(home, ".mywant", "notifications.yaml")}
}

// open takes the log into the table, once (the file beside it, when there).
func (n *NotificationStore) open() {
	if n.opened {
		return
	}
	n.opened = true
	if filepath.Dir(n.path) != mywant.MyWantHomeDir() {
		return // a store elsewhere (a test) keeps its file
	}
	t, err := mywant.Table("notifications")
	if err != nil {
		log.Printf("[NOTIFICATIONS] the database: %v — kept in notifications.yaml", err)
		return
	}
	if _, err := t.TakeIn(n.path, func(b []byte) ([]mywant.KeptRow, error) {
		var entries []NotificationEntry
		if err := yaml.Unmarshal(b, &entries); err != nil {
			return nil, err
		}
		return notificationRows(entries)
	}); err != nil {
		log.Printf("[NOTIFICATIONS] taking in notifications.yaml: %v", err)
	}
	var entries []NotificationEntry
	_ = t.Each(func(_ string, data []byte) error {
		var e NotificationEntry
		if json.Unmarshal(data, &e) == nil {
			e.Output = slimOutput(e.Output)
			entries = append(entries, e)
		}
		return nil
	})
	n.table, n.cached = t, entries
}

func notificationRows(entries []NotificationEntry) ([]mywant.KeptRow, error) {
	rows := make([]mywant.KeptRow, 0, len(entries))
	seen := make(map[string]int, len(entries))
	for i := range entries {
		b, err := json.Marshal(&entries[i])
		if err != nil {
			return nil, err
		}
		// The log has held two notices of one ID (2 of 500 here): each its
		// own row, the second and after named by their count.
		id := entries[i].ID
		if k := seen[id]; k > 0 {
			id = fmt.Sprintf("%s#%d", id, k)
		}
		seen[entries[i].ID]++
		rows = append(rows, mywant.KeptRow{ID: id, Data: b})
	}
	return rows, nil
}

// load is the log, oldest first — a copy, since callers edit it and save it back.
func (n *NotificationStore) load() []NotificationEntry {
	n.open()
	if n.table != nil {
		return append([]NotificationEntry(nil), n.cached...)
	}
	if !n.stamp.matches(n.path) {
		stamp := stampOf(n.path) // before reading: a write in between reads again next time
		bytes, err := os.ReadFile(n.path)
		if err != nil {
			n.cached, n.stamp = nil, fileStamp{}
			return nil
		}
		var entries []NotificationEntry
		_ = yaml.Unmarshal(bytes, &entries)
		// A log written before noticeResultMax is made small on its next write.
		for i := range entries {
			entries[i].Output = slimOutput(entries[i].Output)
		}
		n.cached, n.stamp = entries, stamp
	}
	return append([]NotificationEntry(nil), n.cached...)
}

func (n *NotificationStore) save(entries []NotificationEntry) error {
	n.open()
	if n.table != nil {
		rows, err := notificationRows(entries)
		if err != nil {
			return err
		}
		if err := n.table.Sync(rows); err != nil {
			return err
		}
		n.cached = append([]NotificationEntry(nil), entries...)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(n.path), 0o755); err != nil {
		return err
	}
	// One notice at a time into a file beside it, renamed over it: the log
	// runs to megabytes (an alert carries its answer, Output), and a reader
	// must never see half of it. The pieces end to end are the same list.
	tmp := n.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	if len(entries) == 0 {
		w.WriteString("[]\n")
	}
	for i := range entries {
		piece, err := yaml.Marshal(entries[i : i+1])
		if err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
		w.Write(piece)
	}
	if err := w.Flush(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	n.stamp = fileStamp{}
	if err := os.Rename(tmp, n.path); err != nil {
		os.Remove(tmp)
		return err
	}
	n.cached, n.stamp = append([]NotificationEntry(nil), entries...), stampOf(n.path)
	return nil
}

// Record appends one notice, stamping id and time if unset.
func (n *NotificationStore) Record(entry NotificationEntry) error {
	if entry.Message == "" {
		return nil
	}
	now := time.Now()
	if entry.At == "" {
		entry.At = now.Format(time.RFC3339)
	}
	if entry.ID == "" {
		entry.ID = "notif-" + now.UTC().Format("20060102T150405.000000000")
	}

	entry.Output = slimOutput(entry.Output)

	n.mu.Lock()
	defer n.mu.Unlock()

	entries := append(n.load(), entry)
	if len(entries) > maxNotifications {
		entries = entries[len(entries)-maxNotifications:]
	}
	return n.save(entries)
}

// All returns every notice, most-recent first, capped at limit (0 = no cap).
func (n *NotificationStore) All(limit int) []NotificationEntry {
	n.mu.Lock()
	defer n.mu.Unlock()

	entries := n.load()
	reversed := make([]NotificationEntry, 0, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		if limit > 0 && len(reversed) >= limit {
			break
		}
		reversed = append(reversed, entries[i])
	}
	return reversed
}

// Clear drops every stored notice.
func (n *NotificationStore) Clear() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.save([]NotificationEntry{})
}

// ── per-want alerts ─────────────────────────────────────────────────────────

// UnreadWantCounts returns, per want id, how many unread "alert" notices target
// it — the number a tile / minimap badge shows.
func (n *NotificationStore) UnreadWantCounts() map[string]int {
	n.mu.Lock()
	defer n.mu.Unlock()
	counts := map[string]int{}
	for _, e := range n.load() {
		if e.Kind == "alert" && e.TargetType == "want" && e.TargetID != "" && !e.Read {
			counts[e.TargetID]++
		}
	}
	return counts
}

// UnreadWantOutputs returns, per want id, the ids of the outputs its unread
// alerts announce — newest last, the order they were raised in. The canvas
// draws a want's recent outputs and lights up the ones in this list.
func (n *NotificationStore) UnreadWantOutputs() map[string][]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[string][]string{}
	for _, e := range n.load() {
		if e.Kind == "alert" && e.TargetType == "want" && e.TargetID != "" && !e.Read && e.Output != nil && e.Output.ID != "" {
			out[e.TargetID] = append(out[e.TargetID], e.Output.ID)
		}
	}
	return out
}

// UnreadWantMessages is, per want, the words of its newest unread alert —
// what a tile near the person says in full instead of its "♪".
func (n *NotificationStore) UnreadWantMessages() map[string]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[string]string{}
	for _, e := range n.load() { // oldest first: the newest wins
		if e.Kind == "alert" && e.TargetType == "want" && e.TargetID != "" && !e.Read && e.Message != "" {
			out[e.TargetID] = e.Message
		}
	}
	return out
}

// ForWant returns the notices targeting one want, most-recent first (limit 0 =
// all), plus how many of them are unread alerts.
func (n *NotificationStore) ForWant(id string, limit int) (entries []NotificationEntry, unread int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	all := n.load()
	for i := len(all) - 1; i >= 0; i-- {
		e := all[i]
		if e.TargetType != "want" || e.TargetID != id {
			continue
		}
		if e.Kind == "alert" && !e.Read {
			unread++
		}
		if limit == 0 || len(entries) < limit {
			entries = append(entries, e)
		}
	}
	return entries, unread
}

// LatestUnreadAlert is the newest alert on one want not yet read, or nil.
func (n *NotificationStore) LatestUnreadAlert(id string) *NotificationEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	all := n.load()
	for i := len(all) - 1; i >= 0; i-- {
		e := all[i]
		if e.Kind == "alert" && e.TargetType == "want" && e.TargetID == id && !e.Read {
			return &e
		}
	}
	return nil
}

// MarkWantRead flags every unread "alert" notice for one want as read and
// returns how many changed.
func (n *NotificationStore) MarkWantRead(id string) (int, error) {
	ids, err := n.MarkWantReadBy(id, "")
	return len(ids), err
}

// MarkWantReadBy is MarkWantRead, saying how it was read (ReadBy), and
// returning the ids read.
func (n *NotificationStore) MarkWantReadBy(id, by string) ([]string, error) {
	return n.markRead(func(e *NotificationEntry) bool { return e.TargetID == id }, by)
}

// MarkReadIDs flags the unread alerts with these ids read (a murmur and its
// notice share an id), returning those read and their wants.
func (n *NotificationStore) MarkReadIDs(ids []string, by string) ([]string, error) {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	return n.markRead(func(e *NotificationEntry) bool { return want[e.ID] }, by)
}

func (n *NotificationStore) markRead(which func(*NotificationEntry) bool, by string) ([]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	entries := n.load()
	var read []string
	for i := range entries {
		e := &entries[i]
		if e.Kind == "alert" && e.TargetType == "want" && !e.Read && which(e) {
			e.Read, e.ReadBy = true, by
			read = append(read, e.ID)
		}
	}
	if len(read) == 0 {
		return nil, nil
	}
	return read, n.save(entries)
}

// ReadAlerts is how each read alert was read, by id: its ReadBy, or
// "opened" when it was opened (ReadBy empty).
func (n *NotificationStore) ReadAlerts() map[string]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[string]string{}
	for _, e := range n.load() {
		if e.Kind == "alert" && e.Read {
			by := e.ReadBy
			if by == "" {
				by = "opened"
			}
			out[e.ID] = by
		}
	}
	return out
}

// TargetOf is the want an alert is about, or "".
func (n *NotificationStore) TargetOf(id string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, e := range n.load() {
		if e.ID == id {
			return e.TargetID
		}
	}
	return ""
}

// notificationsYAML is the log as notifications.yaml was written.
func notificationsYAML(entries []NotificationEntry) ([]byte, error) {
	if len(entries) == 0 {
		return []byte("[]\n"), nil
	}
	var out []byte
	for i := range entries {
		piece, err := yaml.Marshal(entries[i : i+1])
		if err != nil {
			return nil, err
		}
		out = append(out, piece...)
	}
	return out, nil
}

func init() {
	// A backup still carries notifications.yaml, made from the table.
	mywant.RegisterBackupFile("notifications.yaml", func(string) ([]byte, error) {
		t, err := mywant.Table("notifications")
		if err != nil {
			return nil, err
		}
		var entries []NotificationEntry
		if err := t.Each(func(_ string, data []byte) error {
			var e NotificationEntry
			if err := json.Unmarshal(data, &e); err != nil {
				return err
			}
			entries = append(entries, e)
			return nil
		}); err != nil {
			return nil, err
		}
		return notificationsYAML(entries)
	})
}
