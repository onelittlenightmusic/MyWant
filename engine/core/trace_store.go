//go:build !ios

package mywant

// trace_store.go — where the spans and logs are kept: SQLite, a file a period
// (~/.mywant/trace/2026-12.db, or a day each), the record everything else is
// read from. OpenTelemetry's SDK hands each span and log here as it ends
// (the exporters below, batched — one transaction a flush); a receiver run
// elsewhere is sent them from here (otlpForwarder), from where it was up to,
// so what it missed while down, or before it was set, follows.
//
// Settings (mywant config env set):
//
//	MYWANT_TRACE        on (default) / off — keep nothing, send nothing
//	MYWANT_TRACE_SHARD  month (default) / day — a file a period
//	MYWANT_TRACE_KEEP   how long a file is kept (90d, 720h); 0 (default): always
//	MYWANT_TRACE_FLUSH  how often what has ended is written (1s)
//	MYWANT_OTEL_STATE   answer (default) / all — a want's state changes sent out
//	MYWANT_OTEL_TEXT    off (default) / on — words said (text.*) sent out

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// TraceSettings are the settings read from the environment.
type TraceSettings struct {
	On    bool
	Shard string // month, day
	Keep  time.Duration
	Flush time.Duration
	State string // what of a want's state goes out: answer, all
	// KeepState: what of a want's state is kept (MYWANT_TRACE_STATE):
	// answer (its answer's fields), all (every change — a clock's every
	// second), off. The want's own history keeps its state either way.
	KeepState string
	Text      bool
}

// TraceSettingsFromEnv reads them.
func TraceSettingsFromEnv() TraceSettings {
	s := TraceSettings{On: true, Shard: "month", Flush: time.Second, State: "answer", KeepState: "answer"}
	switch v := strings.ToLower(os.Getenv("MYWANT_TRACE_STATE")); v {
	case "all", "off":
		s.KeepState = v
	}
	if strings.EqualFold(os.Getenv("MYWANT_TRACE"), "off") {
		s.On = false
	}
	if v := strings.ToLower(os.Getenv("MYWANT_TRACE_SHARD")); v == "day" {
		s.Shard = "day"
	}
	s.Keep = parseKeep(os.Getenv("MYWANT_TRACE_KEEP"))
	if d, err := time.ParseDuration(os.Getenv("MYWANT_TRACE_FLUSH")); err == nil && d > 0 {
		s.Flush = d
	}
	if strings.EqualFold(os.Getenv("MYWANT_OTEL_STATE"), "all") {
		s.State = "all"
	}
	s.Text = strings.EqualFold(os.Getenv("MYWANT_OTEL_TEXT"), "on")
	return s
}

// parseKeep: "90d", "720h", "0" / "" (always).
func parseKeep(v string) time.Duration {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" || v == "0" {
		return 0
	}
	if strings.HasSuffix(v, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil && n > 0 {
			return time.Duration(n) * 24 * time.Hour
		}
		return 0
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	return 0
}

// ── The files ───────────────────────────────────────────────────────────────

type traceShards struct {
	dir  string
	unit string
	mu   sync.Mutex
	dbs  map[string]*sql.DB
}

func newTraceShards(dir, unit string) *traceShards {
	return &traceShards{dir: dir, unit: unit, dbs: map[string]*sql.DB{}}
}

func (t *traceShards) period(at time.Time) string {
	at = at.Local()
	if t.unit == "day" {
		return at.Format("2006-01-02")
	}
	return at.Format("2006-01")
}

const traceSchema = `
CREATE TABLE IF NOT EXISTS spans (
  trace_id TEXT NOT NULL, span_id TEXT NOT NULL, parent_id TEXT, name TEXT, kind INTEGER,
  start_ns INTEGER, end_ns INTEGER, status INTEGER, status_msg TEXT,
  want_id TEXT, character TEXT, actor_kind TEXT, actor_id TEXT,
  attrs TEXT, links TEXT, events TEXT);
CREATE INDEX IF NOT EXISTS spans_trace ON spans(trace_id);
CREATE INDEX IF NOT EXISTS spans_want ON spans(want_id);
CREATE INDEX IF NOT EXISTS spans_character ON spans(character);
CREATE TABLE IF NOT EXISTS logs (
  trace_id TEXT, span_id TEXT, at_ns INTEGER, severity INTEGER, body TEXT, event TEXT,
  want_id TEXT, character TEXT, actor_kind TEXT, actor_id TEXT, attrs TEXT);
CREATE INDEX IF NOT EXISTS logs_trace ON logs(trace_id);
CREATE INDEX IF NOT EXISTS logs_want ON logs(want_id);
CREATE INDEX IF NOT EXISTS logs_character ON logs(character);
CREATE TABLE IF NOT EXISTS marks (name TEXT PRIMARY KEY, n INTEGER NOT NULL);`

// db is the file of a period, made when first written.
func (t *traceShards) db(period string) (*sql.DB, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if d, ok := t.dbs[period]; ok {
		return d, nil
	}
	if err := os.MkdirAll(t.dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(t.dir, period+".db")
	d, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if _, err := d.Exec(traceSchema); err != nil {
		d.Close()
		return nil, err
	}
	t.dbs[period] = d
	return d, nil
}

// periods is every file kept, oldest first.
func (t *traceShards) periods() []string {
	ents, _ := os.ReadDir(t.dir)
	var out []string
	for _, e := range ents {
		if n := e.Name(); strings.HasSuffix(n, ".db") && !e.IsDir() {
			out = append(out, strings.TrimSuffix(n, ".db"))
		}
	}
	sort.Strings(out)
	return out
}

// periodEnd is when a period's file ends.
func periodEnd(period string) (time.Time, bool) {
	if t, err := time.ParseInLocation("2006-01-02", period, time.Local); err == nil {
		return t.AddDate(0, 0, 1), true
	}
	if t, err := time.ParseInLocation("2006-01", period, time.Local); err == nil {
		return t.AddDate(0, 1, 0), true
	}
	return time.Time{}, false
}

// prune removes the files whose period ended longer ago than keep.
func (t *traceShards) prune(keep time.Duration, now time.Time) []string {
	if keep <= 0 {
		return nil
	}
	var gone []string
	for _, p := range t.periods() {
		end, ok := periodEnd(p)
		if !ok || now.Sub(end) <= keep {
			continue
		}
		t.mu.Lock()
		if d, ok := t.dbs[p]; ok {
			d.Close()
			delete(t.dbs, p)
		}
		t.mu.Unlock()
		for _, suf := range []string{".db", ".db-wal", ".db-shm"} {
			_ = os.Remove(filepath.Join(t.dir, p+suf))
		}
		gone = append(gone, p)
	}
	return gone
}

func (t *traceShards) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for p, d := range t.dbs {
		d.Close()
		delete(t.dbs, p)
	}
}

// ── Attributes, as kept ─────────────────────────────────────────────────────

type keptAttr struct {
	K string `json:"k"`
	T string `json:"t"`
	V any    `json:"v"`
}

func encodeAttrs(kvs []attribute.KeyValue) string {
	out := make([]keptAttr, 0, len(kvs))
	for _, kv := range kvs {
		out = append(out, keptAttr{K: string(kv.Key), T: kv.Value.Type().String(), V: kv.Value.AsInterface()})
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func decodeAttrs(s string) []attribute.KeyValue {
	var in []keptAttr
	if json.Unmarshal([]byte(s), &in) != nil {
		return nil
	}
	out := make([]attribute.KeyValue, 0, len(in))
	for _, a := range in {
		k := attribute.Key(a.K)
		switch a.T {
		case "BOOL":
			b, _ := a.V.(bool)
			out = append(out, k.Bool(b))
		case "INT64":
			f, _ := a.V.(float64)
			out = append(out, k.Int64(int64(f)))
		case "FLOAT64":
			f, _ := a.V.(float64)
			out = append(out, k.Float64(f))
		case "STRING":
			s, _ := a.V.(string)
			out = append(out, k.String(s))
		default:
			b, _ := json.Marshal(a.V)
			out = append(out, k.String(string(b)))
		}
	}
	return out
}

// attrMap is attributes as a map, for reading.
func attrMap(kvs []attribute.KeyValue) map[string]any {
	m := make(map[string]any, len(kvs))
	for _, kv := range kvs {
		m[string(kv.Key)] = kv.Value.AsInterface()
	}
	return m
}

// who reads the columns a span or log is found by.
func who(kvs []attribute.KeyValue) (wantID, character, actorKind, actorID string) {
	var tk, tid string
	for _, kv := range kvs {
		switch string(kv.Key) {
		case AttrWantID:
			wantID = kv.Value.AsString()
		case AttrCharacter:
			character = kv.Value.AsString()
		case AttrActorKind:
			actorKind = kv.Value.AsString()
		case AttrActorID:
			actorID = kv.Value.AsString()
		case AttrTargetKind:
			tk = kv.Value.AsString()
		case AttrTargetID:
			tid = kv.Value.AsString()
		}
	}
	if wantID == "" {
		if actorKind == ActorWant {
			wantID = actorID
		} else if tk == ActorWant {
			wantID = tid
		}
	}
	if character == "" {
		if actorKind == ActorCharacter {
			character = actorID
		} else if tk == ActorCharacter {
			character = tid
		}
	}
	return
}

// ── Exporters: what ends is written ─────────────────────────────────────────

type sqliteSpanExporter struct{ shards *traceShards }

type keptLink struct {
	Trace string `json:"trace"`
	Span  string `json:"span"`
}

type keptEvent struct {
	Name  string `json:"name"`
	At    int64  `json:"at"`
	Attrs string `json:"attrs,omitempty"`
}

func (e *sqliteSpanExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	byPeriod := map[string][]sdktrace.ReadOnlySpan{}
	for _, s := range spans {
		p := e.shards.period(s.EndTime())
		byPeriod[p] = append(byPeriod[p], s)
	}
	for p, list := range byPeriod {
		d, err := e.shards.db(p)
		if err != nil {
			return err
		}
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		st, err := tx.Prepare(`INSERT INTO spans VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			tx.Rollback()
			return err
		}
		for _, s := range list {
			attrs := s.Attributes()
			w, c, ak, aid := who(attrs)
			var links []keptLink
			for _, l := range s.Links() {
				links = append(links, keptLink{Trace: l.SpanContext.TraceID().String(), Span: l.SpanContext.SpanID().String()})
			}
			var evs []keptEvent
			for _, ev := range s.Events() {
				evs = append(evs, keptEvent{Name: ev.Name, At: ev.Time.UnixNano(), Attrs: encodeAttrs(ev.Attributes)})
			}
			lb, _ := json.Marshal(links)
			eb, _ := json.Marshal(evs)
			parent := ""
			if s.Parent().IsValid() {
				parent = s.Parent().SpanID().String()
			}
			if _, err := st.Exec(s.SpanContext().TraceID().String(), s.SpanContext().SpanID().String(), parent, s.Name(), int(s.SpanKind()),
				s.StartTime().UnixNano(), s.EndTime().UnixNano(), int(s.Status().Code), s.Status().Description,
				w, c, ak, aid, encodeAttrs(attrs), string(lb), string(eb)); err != nil {
				st.Close()
				tx.Rollback()
				return err
			}
		}
		st.Close()
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (e *sqliteSpanExporter) Shutdown(context.Context) error { return nil }

type sqliteLogExporter struct{ shards *traceShards }

func (e *sqliteLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	byPeriod := map[string][]*sdklog.Record{}
	for i := range records {
		at := records[i].Timestamp()
		if at.IsZero() {
			at = records[i].ObservedTimestamp()
		}
		p := e.shards.period(at)
		byPeriod[p] = append(byPeriod[p], &records[i])
	}
	for p, list := range byPeriod {
		d, err := e.shards.db(p)
		if err != nil {
			return err
		}
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		st, err := tx.Prepare(`INSERT INTO logs VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			tx.Rollback()
			return err
		}
		for _, r := range list {
			var attrs []attribute.KeyValue
			r.WalkAttributes(func(kv attribute.KeyValue) bool { attrs = append(attrs, kv); return true })
			w, c, ak, aid := who(attrs)
			at := r.Timestamp()
			if at.IsZero() {
				at = r.ObservedTimestamp()
			}
			tid, sid := "", ""
			if r.TraceID().IsValid() {
				tid = r.TraceID().String()
			}
			if r.SpanID().IsValid() {
				sid = r.SpanID().String()
			}
			if _, err := st.Exec(tid, sid, at.UnixNano(), int(r.Severity()), r.Body().String(), r.EventName(),
				w, c, ak, aid, encodeAttrs(attrs)); err != nil {
				st.Close()
				tx.Rollback()
				return err
			}
		}
		st.Close()
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (e *sqliteLogExporter) Shutdown(context.Context) error   { return nil }
func (e *sqliteLogExporter) ForceFlush(context.Context) error { return nil }

// ── Reading ─────────────────────────────────────────────────────────────────

// TraceFilter narrows a list of traces.
type TraceFilter struct {
	Since, Until time.Time
	WantID       string
	Character    string
	Limit        int
}

// TraceSummary is one trace in a list.
type TraceSummary struct {
	TraceID    string    `json:"traceId"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	Name       string    `json:"name"`
	Spans      int       `json:"spans"`
	Logs       int       `json:"logs"`
	Wants      []string  `json:"wants,omitempty"`
	Characters []string  `json:"characters,omitempty"`
}

// TraceSpan is a span, read.
type TraceSpan struct {
	TraceID  string         `json:"traceId"`
	SpanID   string         `json:"spanId"`
	ParentID string         `json:"parentId,omitempty"`
	Name     string         `json:"name"`
	Start    time.Time      `json:"start"`
	End      time.Time      `json:"end"`
	Millis   float64        `json:"ms"`
	Status   int            `json:"status,omitempty"`
	Error    string         `json:"error,omitempty"`
	Attrs    map[string]any `json:"attrs,omitempty"`
	Links    []keptLink     `json:"links,omitempty"`
}

// TraceLog is a log, read.
type TraceLog struct {
	TraceID string         `json:"traceId,omitempty"`
	SpanID  string         `json:"spanId,omitempty"`
	At      time.Time      `json:"at"`
	Event   string         `json:"event,omitempty"`
	Body    string         `json:"body"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

// TraceDetail is a trace, read: its spans and logs in time order.
type TraceDetail struct {
	TraceID string      `json:"traceId"`
	Spans   []TraceSpan `json:"spans"`
	Logs    []TraceLog  `json:"logs"`
}

var traceRT struct {
	sync.RWMutex
	shards   *traceShards
	settings TraceSettings
}

func currentShards() *traceShards {
	traceRT.RLock()
	defer traceRT.RUnlock()
	return traceRT.shards
}

// ListTraces is the traces kept, newest first.
func ListTraces(f TraceFilter) ([]TraceSummary, error) {
	t := currentShards()
	if t == nil {
		return nil, nil
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 100
	}
	var out []TraceSummary
	ps := t.periods()
	for i := len(ps) - 1; i >= 0 && len(out) < f.Limit; i-- {
		if !f.Since.IsZero() {
			if end, ok := periodEnd(ps[i]); ok && end.Before(f.Since) {
				break
			}
		}
		d, err := t.db(ps[i])
		if err != nil {
			continue
		}
		where, args := []string{"trace_id != ''"}, []any{}
		if !f.Since.IsZero() {
			where, args = append(where, "t >= ?"), append(args, f.Since.UnixNano())
		}
		if !f.Until.IsZero() {
			where, args = append(where, "t <= ?"), append(args, f.Until.UnixNano())
		}
		if f.WantID != "" {
			where, args = append(where, "want_id = ?"), append(args, f.WantID)
		}
		if f.Character != "" {
			where, args = append(where, "character = ?"), append(args, f.Character)
		}
		q := `SELECT trace_id, MIN(t), MAX(t), SUM(s), SUM(1-s), GROUP_CONCAT(DISTINCT want_id), GROUP_CONCAT(DISTINCT character) FROM (
  SELECT trace_id, start_ns AS t, 1 AS s, want_id, character FROM spans
  UNION ALL SELECT trace_id, at_ns AS t, 0 AS s, want_id, character FROM logs) WHERE ` + strings.Join(where, " AND ") +
			` GROUP BY trace_id ORDER BY MAX(t) DESC LIMIT ?`
		rows, err := d.Query(q, append(args, f.Limit-len(out))...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var s TraceSummary
			var a, b int64
			var wants, chars sql.NullString
			if rows.Scan(&s.TraceID, &a, &b, &s.Spans, &s.Logs, &wants, &chars) == nil {
				s.Start, s.End = time.Unix(0, a), time.Unix(0, b)
				s.Wants, s.Characters = splitNonEmpty(wants.String), splitNonEmpty(chars.String)
				out = append(out, s)
			}
		}
		rows.Close()
	}
	for i := range out {
		out[i].Name = traceName(t, out[i].TraceID)
	}
	return out, nil
}

func splitNonEmpty(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// traceName: its first span's name, else its first log's event.
func traceName(t *traceShards, id string) string {
	d, err := GetTrace(id)
	if err != nil {
		return ""
	}
	for _, s := range d.Spans {
		if s.ParentID == "" {
			return s.Name
		}
	}
	if len(d.Spans) > 0 {
		return d.Spans[0].Name
	}
	if len(d.Logs) > 0 {
		return d.Logs[0].Event
	}
	return ""
}

// GetTrace is a trace's spans and logs, from every file.
func GetTrace(id string) (TraceDetail, error) {
	out := TraceDetail{TraceID: id, Spans: []TraceSpan{}, Logs: []TraceLog{}}
	t := currentShards()
	if t == nil {
		return out, nil
	}
	for _, p := range t.periods() {
		d, err := t.db(p)
		if err != nil {
			continue
		}
		rows, err := d.Query(`SELECT span_id, parent_id, name, start_ns, end_ns, status, status_msg, attrs, links FROM spans WHERE trace_id = ?`, id)
		if err == nil {
			for rows.Next() {
				var s TraceSpan
				var a, b int64
				var attrs, links string
				var parent, msg sql.NullString
				if rows.Scan(&s.SpanID, &parent, &s.Name, &a, &b, &s.Status, &msg, &attrs, &links) == nil {
					s.TraceID, s.ParentID, s.Error = id, parent.String, msg.String
					s.Start, s.End = time.Unix(0, a), time.Unix(0, b)
					s.Millis = float64(b-a) / 1e6
					s.Attrs = attrMap(decodeAttrs(attrs))
					_ = json.Unmarshal([]byte(links), &s.Links)
					out.Spans = append(out.Spans, s)
				}
			}
			rows.Close()
		}
		rows, err = d.Query(`SELECT span_id, at_ns, event, body, attrs FROM logs WHERE trace_id = ?`, id)
		if err == nil {
			for rows.Next() {
				var l TraceLog
				var at int64
				var sid, ev, body sql.NullString
				var attrs string
				if rows.Scan(&sid, &at, &ev, &body, &attrs) == nil {
					l.TraceID, l.SpanID, l.Event, l.Body = id, sid.String, ev.String, body.String
					l.At = time.Unix(0, at)
					l.Attrs = attrMap(decodeAttrs(attrs))
					out.Logs = append(out.Logs, l)
				}
			}
			rows.Close()
		}
	}
	sort.Slice(out.Spans, func(i, j int) bool { return out.Spans[i].Start.Before(out.Spans[j].Start) })
	sort.Slice(out.Logs, func(i, j int) bool { return out.Logs[i].At.Before(out.Logs[j].At) })
	return out, nil
}

// TraceFiles is the files kept (periods), oldest first.
func TraceFiles() []string {
	if t := currentShards(); t != nil {
		return t.periods()
	}
	return nil
}

// spanID / traceID parse the hex kept.
func parseTraceID(s string) trace.TraceID {
	id, _ := trace.TraceIDFromHex(s)
	return id
}

func parseSpanID(s string) trace.SpanID {
	id, _ := trace.SpanIDFromHex(s)
	return id
}

