package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mywant/engine/safefile"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

// maxNotifications caps the robot-bubble log kept (entries with no Kind).
// Oldest entries are dropped first.
const maxNotifications = 500

// maxToldNotices caps the rest — alerts and the notices told to the devices
// and the murmurs and questions (about sixteen notices a day here, 1,173
// murmurs, 2026-12) — kept apart from the bubble log so a
// busy GUI does not push out what a rating, the mute offer (thirty days back,
// muteOfferAfter) and the murmur measures read.
const maxToldNotices = 10000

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

	// Notice: what a notice told to the devices keeps (Kind "notice" when it
	// is that alone, no alert on a tile) — once notices.jsonl and the ratings
	// beside it, now its row here: a murmur and its notice share an id.
	Notice *noticeFacts `json:"notice,omitempty" yaml:"notice,omitempty"`
	// Reads: when it was first read each way (opened, dismissed, rated, list,
	// near, answered) — once notice-reads.jsonl.
	Reads map[string]string `json:"reads,omitempty" yaml:"reads,omitempty"`
	// Shown: when it was first in view each place (board, device) — once
	// notice-shown.jsonl (murmur_measures.go).
	Shown map[string]string `json:"shown,omitempty" yaml:"shown,omitempty"`
	// Ask: what a want asked of the person (Kind "ask", ask_rows.go).
	Ask *askFacts `json:"ask,omitempty" yaml:"ask,omitempty"`
	// Murmur: what was said on the board (murmurs.go) — Kind "murmur" when
	// it is that alone; a want's murmur at a timing shares its alert's id.
	Murmur *ws.Murmur `json:"murmur,omitempty" yaml:"murmur,omitempty"`

	// Trace: the trace it was born in (a traceparent), kept from when it is
	// first written (row_trace.go). Links: what it is joined to. Readers:
	// who read it, how, on which device.
	Trace   string      `json:"trace,omitempty"   yaml:"trace,omitempty"`
	Links   []rowLink   `json:"links,omitempty"   yaml:"links,omitempty"`
	Readers []rowReader `json:"readers,omitempty" yaml:"readers,omitempty"`
}

// murmurKind is the Kind of a murmur kept with no alert.
const murmurKind = "murmur"

// noticeFacts is a notice as it was told to the devices, and its rating now.
type noticeFacts struct {
	WantID   string `json:"wantId,omitempty"   yaml:"wantId,omitempty"`
	Want     string `json:"want,omitempty"     yaml:"want,omitempty"`
	WantType string `json:"wantType,omitempty" yaml:"wantType,omitempty"`
	// Character: the character it is from, when it is a character's.
	Character string          `json:"character,omitempty" yaml:"character,omitempty"`
	Moment    string          `json:"moment,omitempty"    yaml:"moment,omitempty"`
	Timings   []string        `json:"timings,omitempty"   yaml:"timings,omitempty"`
	News      *decisionAnswer `json:"news,omitempty"      yaml:"news,omitempty"`
	Hearers   []string        `json:"hearers,omitempty"   yaml:"hearers,omitempty"`
	// The last rating given (up | down | none: taken back), when, by which
	// character, on which device.
	Rating  string `json:"rating,omitempty"  yaml:"rating,omitempty"`
	RatedAt string `json:"ratedAt,omitempty" yaml:"ratedAt,omitempty"`
	RatedBy string `json:"ratedBy,omitempty" yaml:"ratedBy,omitempty"`
	RatedOn string `json:"ratedOn,omitempty" yaml:"ratedOn,omitempty"`
}

// noticeKind is the Kind of a notice told to the devices with no alert.
const noticeKind = "notice"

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
	// onChange is told each entry written (added or changed), after the
	// write, outside the lock — the one place what is kept is handed on
	// (notice_slots.go).
	onChange func(NotificationEntry)
	stamp    fileStamp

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
	var strays []string
	_ = t.Each(func(id string, data []byte) error {
		var e NotificationEntry
		if json.Unmarshal(data, &e) == nil && e.ID == id {
			e.Output = slimOutput(e.Output)
			entries = append(entries, e)
		} else {
			strays = append(strays, id) // a second of one ID, kept as ID#n before
		}
		return nil
	})
	if len(strays) > 0 {
		_ = t.Delete(strays...)
	}
	n.table, n.cached = t, entries
	n.takeInNotices()
}

// notificationRows is the log as rows, one an ID — the newest of an ID.
func notificationRows(entries []NotificationEntry) ([]mywant.KeptRow, error) {
	last := make(map[string]int, len(entries))
	for i := range entries {
		last[entries[i].ID] = i
	}
	rows := make([]mywant.KeptRow, 0, len(entries))
	for i := range entries {
		if last[entries[i].ID] != i {
			continue
		}
		b, err := json.Marshal(&entries[i])
		if err != nil {
			return nil, err
		}
		rows = append(rows, mywant.KeptRow{ID: entries[i].ID, Data: b})
	}
	return rows, nil
}

// load is the log, oldest first — the store's own, under n.mu: read it, or
// edit it in place through edit. Not copied: it runs to thousands of rows
// with the murmurs, and a copy each call is what a notice, a read or a
// poll of the unread would pay.
func (n *NotificationStore) load() []NotificationEntry {
	n.open()
	if n.table != nil {
		return n.cached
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
	return n.cached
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
	n.stamp = fileStamp{}
	if err := safefile.WriteFunc(n.path, 0o644, func(out io.Writer) error {
		w := bufio.NewWriter(out)
		if len(entries) == 0 {
			w.WriteString("[]\n")
		}
		for i := range entries {
			piece, err := yaml.Marshal(entries[i : i+1])
			if err != nil {
				return err
			}
			w.Write(piece)
		}
		return w.Flush()
	}); err != nil {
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

	if entry.Trace == "" {
		entry.Trace = takeBornIn(entry.ID)
	}
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		if i := entryAt(entries, entry.ID); i >= 0 { // said again under its id: the row
			carryOver(&entry, entries[i])
			entries[i] = entry
			return entries, []int{i}
		}
		return append(entries, entry), []int{len(entries)}
	})
}

// keepLog says which entries stay: the newest maxNotifications of the bubble
// log, and the newest maxToldNotices of the rest.
func keepLog(entries []NotificationEntry) []bool {
	keep := make([]bool, len(entries))
	bubbles, told := 0, 0
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == murmurKind { // kept to maxMurmurs by murmurs.go
			keep[i] = entries[i].Murmur != nil
		} else if entries[i].Kind == "" && entries[i].Notice == nil {
			bubbles++
			keep[i] = bubbles <= maxNotifications
		} else {
			told++
			keep[i] = told <= maxToldNotices
		}
	}
	return keep
}

// write keeps entries — the cached log with the entries at changed edited or
// added after it — under n.mu: in the table, each changed row Put (its ID,
// the row) and the rows let go (keepLog) deleted, nothing else; in a file,
// the whole log. It returns the entries written, for onChange.
func (n *NotificationStore) write(entries []NotificationEntry, changed map[int]bool) ([]NotificationEntry, error) {
	keep := keepLog(entries)
	var written []NotificationEntry
	var gone []string
	for i := range entries {
		if !keep[i] {
			gone = append(gone, entries[i].ID) // one never written: no row, nothing deleted
			continue
		}
		if changed[i] {
			written = append(written, entries[i])
			if n.table != nil {
				b, err := json.Marshal(&entries[i])
				if err != nil {
					return nil, err
				}
				if err := n.table.Put(entries[i].ID, b); err != nil {
					return nil, err
				}
			}
		}
	}
	out := entries
	if len(gone) > 0 || len(written) < len(changed) {
		out = make([]NotificationEntry, 0, len(entries))
		for i := range entries {
			if keep[i] {
				out = append(out, entries[i])
			}
		}
	}
	if n.table == nil {
		return written, n.save(out)
	}
	if len(gone) > 0 {
		if err := n.table.Delete(gone...); err != nil {
			return nil, err
		}
	}
	n.cached = out
	return written, nil
}

// edit changes the log under the lock — fn returns it with the indexes it
// changed or added — writes those, and tells onChange of them after.
func (n *NotificationStore) edit(fn func(entries []NotificationEntry) ([]NotificationEntry, []int)) error {
	n.mu.Lock()
	entries, idx := fn(n.load())
	var written []NotificationEntry
	var err error
	if len(idx) > 0 {
		changed := make(map[int]bool, len(idx))
		for _, i := range idx {
			changed[i] = true
		}
		written, err = n.write(entries, changed)
	}
	hook := n.onChange
	n.mu.Unlock()
	if hook != nil {
		for _, e := range written {
			hook(e)
		}
	}
	return err
}

// OnChange sets what is told of each entry written.
func (n *NotificationStore) OnChange(fn func(NotificationEntry)) {
	n.mu.Lock()
	n.onChange = fn
	n.mu.Unlock()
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
		if k := entries[i].Kind; k == noticeKind || k == askKind || k == murmurKind || k == eventKind { // GET /notices, the asks, the murmurs: not this log
			continue
		}
		reversed = append(reversed, outward(entries[i]))
	}
	return reversed
}

// outward is e as the log's lists give it: without what the row keeps for
// itself — the murmur it is (GET /murmurs), the notice's and the ask's facts
// (GET /notices, the asks) — which made 50 alerts 600 KB.
func outward(e NotificationEntry) NotificationEntry {
	e.Murmur, e.Notice, e.Ask = nil, nil, nil
	return e
}

// Clear drops every stored notice.
func (n *NotificationStore) Clear() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	// The notices told to the devices stay, for their ratings (GET /notices):
	// only what they raised on the board goes.
	var kept []NotificationEntry
	for _, e := range n.load() {
		if e.Kind == murmurKind {
			kept = append(kept, e)
			continue
		}
		if e.Notice != nil {
			e.Kind, e.Read, e.ReadBy, e.Output = noticeKind, false, "", nil
			kept = append(kept, e)
		}
	}
	return n.save(kept)
}

// ── notices told to the devices ─────────────────────────────────────────────

// Tell keeps a notice told to the devices: on the alert of its id when there
// is one (a murmur and its notice are one), else a row of its own.
func (n *NotificationStore) Tell(r noticeRecord) error {
	if r.At == "" {
		r.At = time.Now().Format(time.RFC3339)
	}
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		i := entryAt(entries, r.ID)
		entries = tellInto(entries, i, r)
		if i < 0 {
			i = len(entries) - 1
		}
		return entries, []int{i}
	})
}

// entryAt is the newest entry of this id, or -1.
func entryAt(entries []NotificationEntry, id string) int {
	if id == "" {
		return -1
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].ID == id {
			return i
		}
	}
	return -1
}

// tellInto puts r on entries[i], or adds it when i < 0.
func tellInto(entries []NotificationEntry, i int, r noticeRecord) []NotificationEntry {
	facts := &noticeFacts{WantID: r.WantID, Want: r.Want, WantType: r.WantType, Character: r.Character,
		Moment: r.Moment, Timings: r.Timings, News: r.News, Hearers: r.Hearers}
	if i < 0 {
		if r.ID == "" {
			r.ID = "notice-" + time.Now().UTC().Format("20060102T150405.000000000")
		}
		e := NotificationEntry{ID: r.ID, At: r.At, Message: r.Text, Kind: noticeKind,
			Labels: r.Labels, Notice: facts, Trace: r.Trace}
		addLinks(&e, r.Links)
		return append(entries, e)
	}
	e := &entries[i]
	if e.Trace == "" {
		e.Trace = r.Trace
	}
	addLinks(e, r.Links)
	if old := e.Notice; old != nil { // told again: its rating stays
		facts.Rating, facts.RatedAt, facts.RatedBy, facts.RatedOn = old.Rating, old.RatedAt, old.RatedBy, old.RatedOn
	}
	e.Notice = facts
	if e.Labels == nil {
		e.Labels = r.Labels
	}
	if e.Message == "" {
		e.Message = r.Text
	}
	return entries
}

// Notice is the notice told of this id.
func (n *NotificationStore) Notice(id string) (noticeRecord, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	entries := n.load()
	if i := entryAt(entries, id); i >= 0 && entries[i].Notice != nil {
		return entries[i].noticeRecord(), true
	}
	return noticeRecord{}, false
}

// Notices is the notices told, oldest first.
func (n *NotificationStore) Notices() []NotificationEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []NotificationEntry
	for _, e := range n.load() {
		if e.Notice != nil {
			out = append(out, e)
		}
	}
	return out
}

// allRows is every entry kept, oldest first — notices told alone too — a copy.
func (n *NotificationStore) allRows() []NotificationEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]NotificationEntry(nil), n.load()...)
}

// eachRow calls fn with every entry, oldest first, under the lock (fn must
// not call the store); false from fn stops.
func (n *NotificationStore) eachRow(fn func(e *NotificationEntry) bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	entries := n.load()
	for i := range entries {
		if !fn(&entries[i]) {
			return
		}
	}
}

// noticeRecord is the notice as GET /notices tells it.
func (e NotificationEntry) noticeRecord() noticeRecord {
	f := e.Notice
	if f == nil {
		f = &noticeFacts{}
	}
	return noticeRecord{ID: e.ID, At: e.At, WantID: f.WantID, Want: f.Want, WantType: f.WantType,
		Character: f.Character, Text: e.Message, Moment: f.Moment, Timings: f.Timings, Labels: e.Labels, News: f.News,
		Hearers: f.Hearers}
}

// Rate keeps the rating given to a notice — the last stands.
func (n *NotificationStore) Rate(id, rating, at, by, device string) error {
	found := false
	err := n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		i := entryAt(entries, id)
		if i < 0 || entries[i].Notice == nil {
			return entries, nil
		}
		found = true
		f := *entries[i].Notice
		f.Rating, f.RatedAt, f.RatedBy, f.RatedOn = rating, at, by, device
		entries[i].Notice = &f
		return entries, []int{i}
	})
	if err == nil && !found {
		err = fmt.Errorf("notice %s not kept", id)
	}
	return err
}

// NoteRead keeps when the entry of this id was first read this way.
func (n *NotificationStore) NoteRead(id, by string) error {
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		i := entryAt(entries, id)
		if i < 0 || !noteReadOn(&entries[i], by, time.Now().Format(time.RFC3339)) {
			return entries, nil
		}
		return entries, []int{i}
	})
}

// NoteReads is NoteRead for these ids, in one write.
func (n *NotificationStore) NoteReads(ids []string, by string) error {
	return n.NoteReadsBy(ids, rowReader{How: by})
}

// NoteReadsBy keeps who read these, how, on which device — each first
// reading this way, and the reader beside it.
func (n *NotificationStore) NoteReadsBy(ids []string, r rowReader) error {
	if r.At == "" {
		r.At = time.Now().Format(time.RFC3339)
	}
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		var idx []int
		for _, id := range ids {
			i := entryAt(entries, id)
			if i < 0 {
				continue
			}
			first := noteReadOn(&entries[i], r.How, r.At)
			added := false
			if r.Device != "" || r.Character != "" {
				dup := false
				for _, h := range entries[i].Readers {
					if h.How == r.How && h.Device == r.Device && h.Character == r.Character {
						dup = true
						break
					}
				}
				if !dup {
					entries[i].Readers = append(append([]rowReader(nil), entries[i].Readers...), r)
					added = true
				}
			}
			if first || added {
				idx = append(idx, i)
			}
		}
		return entries, idx
	})
}

// LinkRow joins a row to more (rowLink), when not already.
func (n *NotificationStore) LinkRow(id string, ls ...rowLink) error {
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		if i := entryAt(entries, id); i >= 0 && addLinks(&entries[i], ls) {
			return entries, []int{i}
		}
		return entries, nil
	})
}

// RowTrace is the trace a row is in (its own, worked out, when it kept none).
func (n *NotificationStore) RowTrace(id string) string {
	tp := ""
	n.eachRow(func(e *NotificationEntry) bool {
		if e.ID == id {
			tp = rowTraceparent(*e)
		}
		return true
	})
	return tp
}

func noteReadOn(e *NotificationEntry, by, at string) bool {
	if _, had := e.Reads[by]; had {
		return false
	}
	reads := make(map[string]string, len(e.Reads)+1)
	for k, v := range e.Reads {
		reads[k] = v
	}
	reads[by] = at
	e.Reads = reads
	return true
}

// FirstRead is how it was first read: its alert's way (opened, when it says
// none), else the earliest kept in Reads; "" when unread.
func (e NotificationEntry) FirstRead() string {
	if e.Kind == "alert" && e.Read {
		if e.ReadBy == "" {
			return "opened"
		}
		return e.ReadBy
	}
	by, at := "", ""
	for k, v := range e.Reads {
		if at == "" || v < at || (v == at && k < by) {
			by, at = k, v
		}
	}
	return by
}

// takeInNotices takes notices.jsonl, notice-ratings.jsonl and
// notice-reads.jsonl into the log, once, and renames them .imported: each
// notice onto the alert of its id, or a row of its own, in the order told.
func (n *NotificationStore) takeInNotices() {
	path := noticesFile()
	entries := n.load()
	took := false
	if _, err := os.Stat(path); err == nil {
		took = true
		readJSONLines(path, func(r noticeRecord) {
			entries = tellInto(entries, entryAt(entries, r.ID), r)
		})
		readJSONLines(noticeRatingsFile(), func(r noticeRating) {
			if i := entryAt(entries, r.ID); i >= 0 && entries[i].Notice != nil {
				f := *entries[i].Notice
				f.Rating, f.RatedAt, f.RatedBy, f.RatedOn = r.Rating, r.At, r.Character, r.Device
				entries[i].Notice = &f
			}
		})
		readJSONLines(noticeReadsFile(), func(r noticeRead) {
			if i := entryAt(entries, r.ID); i >= 0 {
				noteReadOn(&entries[i], r.By, r.At)
			}
		})
	}
	entries, tookAsks := takeInAsks(entries)
	if !took && !tookAsks {
		return
	}
	sortByAt(entries)
	keep := keepLog(entries)
	out := entries[:0]
	for i := range entries {
		if keep[i] {
			out = append(out, entries[i])
		}
	}
	if err := n.save(out); err != nil {
		log.Printf("[NOTIFICATIONS] taking in the notices and asks: %v", err)
		return
	}
	for _, p := range []string{path, noticeRatingsFile(), noticeReadsFile(), initiativeHomeFile(asksFile)} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Rename(p, p+".imported")
		}
	}
	log.Printf("[NOTIFICATIONS] took the notices and asks into the log (%d kept)", len(out))
}

// homeNotices is the log in ~/.mywant — the server's, and where a notice is
// told from anywhere (noteNotice): one store, one cache. Made again when the
// home changes (a test's HOME).
var homeNotices struct {
	sync.Mutex
	dir   string
	store *NotificationStore
}

// forgetNoticeStore drops the store (a test's restart).
func forgetNoticeStore() {
	homeNotices.Lock()
	homeNotices.store = nil
	homeNotices.Unlock()
}

func noticeStore() *NotificationStore {
	dir := mywant.MyWantHomeDir()
	homeNotices.Lock()
	defer homeNotices.Unlock()
	if homeNotices.store == nil || homeNotices.dir != dir {
		homeNotices.store, homeNotices.dir = newNotificationStore(), dir
	}
	return homeNotices.store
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

// Has: an alert of this id is kept.
func (n *NotificationStore) Has(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, e := range n.load() {
		if e.ID == id && e.Kind == "alert" {
			return true
		}
	}
	return false
}

// UnreadIDs is the ids of these wants' unread alerts, oldest first.
func (n *NotificationStore) UnreadIDs(wantIDs []string) []string {
	of := map[string]bool{}
	for _, id := range wantIDs {
		of[id] = true
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []string
	for _, e := range n.load() {
		if e.Kind == "alert" && e.TargetType == "want" && !e.Read && of[e.TargetID] {
			out = append(out, e.ID)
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
		if k := e.Kind; k == noticeKind || k == askKind || k == murmurKind {
			continue
		}
		if e.Kind == "alert" && !e.Read {
			unread++
		}
		if limit == 0 || len(entries) < limit {
			entries = append(entries, outward(e))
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
	var read []string
	err := n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		var idx []int
		for i := range entries {
			e := &entries[i]
			if e.Kind == "alert" && e.TargetType == "want" && !e.Read && which(e) {
				e.Read, e.ReadBy = true, by
				read = append(read, e.ID)
				idx = append(idx, i)
			}
		}
		return entries, idx
	})
	if len(read) == 0 {
		return nil, err
	}
	return read, err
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

// ── murmurs ─────────────────────────────────────────────────────────────────

// keepMurmurs writes these murmurs (said, heard or answered) onto their rows
// — the alert of the same id, or a row of their own — and lets those of the
// gone ids go: the row, when it was the murmur alone.
func (n *NotificationStore) keepMurmurs(changed []ws.Murmur, gone []string) error {
	return n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		var idx []int
		for _, id := range gone {
			if i := entryAt(entries, id); i >= 0 && entries[i].Murmur != nil {
				entries[i].Murmur = nil
				idx = append(idx, i)
			}
		}
		for k := range changed {
			m := changed[k]
			if i := entryAt(entries, m.Metadata.ID); i >= 0 {
				entries[i].Murmur = &m
				idx = append(idx, i)
				continue
			}
			entries = append(entries, NotificationEntry{ID: m.Metadata.ID, At: m.Metadata.At, Message: m.Spec.Text,
				Kind: murmurKind, Murmur: &m, Trace: takeBornIn(m.Metadata.ID)})
			idx = append(idx, len(entries)-1)
		}
		return entries, idx
	})
}

// keptMurmurs is the murmurs kept, oldest first.
func (n *NotificationStore) keptMurmurs() []ws.Murmur {
	var out []ws.Murmur
	n.eachRow(func(e *NotificationEntry) bool {
		if e.Murmur != nil {
			out = append(out, *e.Murmur)
		}
		return true
	})
	return out
}

// NoteShown keeps where these were first in view; the entries newly shown
// there are returned.
func (n *NotificationStore) NoteShown(ids []string, where, at string) []NotificationEntry {
	var shown []NotificationEntry
	_ = n.edit(func(entries []NotificationEntry) ([]NotificationEntry, []int) {
		var idx []int
		for _, id := range ids {
			i := entryAt(entries, id)
			if i < 0 {
				continue
			}
			if _, had := entries[i].Shown[where]; had {
				continue
			}
			m := make(map[string]string, len(entries[i].Shown)+1)
			for k, v := range entries[i].Shown {
				m[k] = v
			}
			m[where] = at
			entries[i].Shown = m
			idx = append(idx, i)
			shown = append(shown, entries[i])
		}
		return entries, idx
	})
	return shown
}
