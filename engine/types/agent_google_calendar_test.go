package types

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	. "mywant/engine/core"
)

// fakeCalendar is a Google Calendar that keeps events in memory.
type fakeCalendar struct {
	mu     sync.Mutex
	events map[string]map[string]any // id → event
	calls  []string
	next   int
}

func (f *fakeCalendar) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		if !strings.HasPrefix(r.URL.Path, "/calendars/primary/events") || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "bad", 400)
			return
		}
		id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/calendars/primary/events"), "/")
		switch r.Method {
		case "GET":
			key := strings.TrimPrefix(r.URL.Query().Get("privateExtendedProperty"), "mywant_key=")
			var items []any
			for id, e := range f.events {
				p := e["extendedProperties"].(map[string]any)["private"].(map[string]any)
				if p["mywant_key"] == key {
					items = append(items, map[string]any{"id": id, "htmlLink": "https://cal/" + id})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case "POST":
			var e map[string]any
			_ = json.NewDecoder(r.Body).Decode(&e)
			f.next++
			id := "ev" + string(rune('0'+f.next))
			f.events[id] = e
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "htmlLink": "https://cal/" + id})
		case "DELETE":
			if _, ok := f.events[id]; !ok {
				http.Error(w, "gone", http.StatusGone)
				return
			}
			delete(f.events, id)
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func calendarTestSetup(t *testing.T, answerers []Answerer, inquiry func() *Inquiry) (*fakeCalendar, *Want) {
	t.Helper()
	f := &fakeCalendar{events: map[string]map[string]any{}}
	srv := httptest.NewServer(f.handler(t))
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.FixedZone("JST", 9*3600))
	saved := []any{calendarAPIBase, calendarAccess, calendarFind, calendarInquire, calendarNow}
	calendarAPIBase = srv.URL
	calendarAccess = func(context.Context, *Want, string) (string, error) { return "tok", nil }
	calendarFind = func(words string, need []string) ([]Answerer, error) {
		if words != "ゴルフの予約" || len(need) != 1 || need[0] != MurmurLabelTime {
			t.Errorf("find %q %v", words, need)
		}
		return answerers, nil
	}
	calendarInquire = func(ref, capability, asker string) (*Inquiry, error) { return inquiry(), nil }
	calendarNow = func() time.Time { return now }
	t.Cleanup(func() {
		srv.Close()
		calendarAPIBase = saved[0].(string)
		calendarAccess = saved[1].(func(context.Context, *Want, string) (string, error))
		calendarFind = saved[2].(func(string, []string) ([]Answerer, error))
		calendarInquire = saved[3].(func(string, string, string) (*Inquiry, error))
		calendarNow = saved[4].(func() time.Time)
	})
	def, err := LoadWantTypeDefinition("../bundled/want_types/system/google_calendar.yaml")
	if err != nil {
		t.Fatal(err)
	}
	w := &Want{Metadata: Metadata{ID: "c1", Name: "golf-to-calendar", Type: "google_calendar"}}
	w.WantTypeDefinition = def
	w.SetStateLabels(def)
	w.SetCurrent("what", "ゴルフの予約")
	return f, w
}

func golfItem(at, store string) ChangeItem {
	return ChangeItem{Key: at, Labels: map[string]string{
		MurmurLabelTime: at, MurmurLabelPlace: store, ItemLabelTitle: "スマートゴルフ " + store, ItemLabelURL: "https://golf/" + store,
	}}
}

func TestGoogleCalendarSync(t *testing.T) {
	items := []ChangeItem{
		golfItem("2026-12-14T09:00:00+09:00", "北新宿店"),
		golfItem("2026-12-01T09:00:00+09:00", "北新宿店"), // past: not put on
	}
	golf := []Answerer{{WantName: "golf", Capability: "reservations"}}
	f, w := calendarTestSetup(t, golf, func() *Inquiry {
		return &Inquiry{WantName: "golf", Capability: "reservations", Status: WantStatusAchieved, Items: items}
	})

	if err := executeGoogleCalendarSync(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if s := GetCurrent(w, "sync_status", ""); s != "done" {
		t.Fatalf("status %q: %s / %s", s, GetCurrent(w, "summary", ""), GetCurrent(w, "error", ""))
	}
	if GetCurrent(w, "source_want", "") != "golf" || GetCurrent(w, "source_capability", "") != "reservations" {
		t.Fatal("source not kept")
	}
	if len(f.events) != 1 {
		t.Fatalf("events on calendar %v", f.events)
	}
	for _, e := range f.events {
		if e["summary"] != "スマートゴルフ 北新宿店" || e["location"] != "北新宿店" ||
			e["start"].(map[string]any)["dateTime"] != "2026-12-14T09:00:00+09:00" ||
			e["end"].(map[string]any)["dateTime"] != "2026-12-14T10:00:00+09:00" {
			t.Fatalf("event %v", e)
		}
	}
	if got := calendarEvents(w); len(got) != 1 || got[0].EventID == "" || got[0].Link == "" {
		t.Fatalf("kept %+v", got)
	}

	// Again, the same answer: nothing made twice.
	_ = executeGoogleCalendarSync(context.Background(), w)
	if len(f.events) != 1 {
		t.Fatalf("made twice %v", f.events)
	}
	// Its record lost: found on the calendar by its key, not made again.
	w.SetCurrent("events", []any{})
	_ = executeGoogleCalendarSync(context.Background(), w)
	if len(f.events) != 1 || len(calendarEvents(w)) != 1 {
		t.Fatalf("record lost: calendar %v kept %v", f.events, calendarEvents(w))
	}

	// Cancelled: gone from the answer while still to come — taken off.
	items = []ChangeItem{items[1]}
	_ = executeGoogleCalendarSync(context.Background(), w)
	if len(f.events) != 0 || len(calendarEvents(w)) != 0 {
		t.Fatalf("not taken off: %v %v", f.events, calendarEvents(w))
	}
}

func TestGoogleCalendarKeepsWhatAFailedAnswerLeftOut(t *testing.T) {
	status := WantStatusAchieved
	items := []ChangeItem{golfItem("2026-12-14T09:00:00+09:00", "北新宿店")}
	f, w := calendarTestSetup(t, []Answerer{{WantName: "golf", Capability: "reservations"}}, func() *Inquiry {
		return &Inquiry{WantName: "golf", Capability: "reservations", Status: status, Items: items}
	})
	_ = executeGoogleCalendarSync(context.Background(), w)
	status, items = WantStatusFailed, nil
	_ = executeGoogleCalendarSync(context.Background(), w)
	if len(f.events) != 1 {
		t.Fatal("a failed want's empty answer took the event off")
	}
}

func TestGoogleCalendarChoosingAndNone(t *testing.T) {
	var asked []Proposal
	AskPersonFunc = func(_ *Want, _ string, ps []Proposal) { asked = append(asked, ps...) }
	t.Cleanup(func() { AskPersonFunc = nil })
	two := []Answerer{{WantName: "golf-a", Capability: "reservations"}, {WantName: "golf-b", Capability: "reservations"}}
	f, w := calendarTestSetup(t, two, func() *Inquiry { return nil })
	_ = executeGoogleCalendarSync(context.Background(), w)
	if GetCurrent(w, "sync_status", "") != "choosing" {
		t.Fatalf("status %q", GetCurrent(w, "sync_status", ""))
	}
	if c := GetCurrent[[]any](w, "candidates", nil); len(c) != 2 || c[0] != "golf-a" {
		t.Fatalf("candidates %v", c)
	}
	if len(f.calls) != 0 {
		t.Fatalf("called the calendar %v", f.calls)
	}
	if len(asked) != 1 || len(asked[0].Choices) != 2 || asked[0].Choices[1].Action != ProposeSetParam || asked[0].Choices[1].Value != "golf-b" {
		t.Fatalf("asked %+v", asked)
	}

	_, w2 := calendarTestSetup(t, nil, func() *Inquiry { return nil })
	_ = executeGoogleCalendarSync(context.Background(), w2)
	if GetCurrent(w2, "sync_status", "") != "no_source" {
		t.Fatalf("status %q", GetCurrent(w2, "sync_status", ""))
	}
}

func TestGoogleCalendarWaitsForConsent(t *testing.T) {
	_, w := calendarTestSetup(t, []Answerer{{WantName: "golf", Capability: "reservations"}}, func() *Inquiry {
		return &Inquiry{WantName: "golf", Capability: "reservations", Status: WantStatusAchieved}
	})
	calendarAccess = func(ctx context.Context, want *Want, scope string) (string, error) {
		return "", googleAskConsent(want, scope)
	}
	t.Setenv("GOOGLE_CLIENT_ID", "cid")
	_ = executeGoogleCalendarSync(context.Background(), w)
	if GetCurrent(w, "sync_status", "") != "waiting_auth" {
		t.Fatalf("status %q", GetCurrent(w, "sync_status", ""))
	}
	u := GetCurrent(w, "auth_url", "")
	if !strings.Contains(u, "client_id=cid") || !strings.Contains(u, "calendar.events") || !strings.Contains(u, "drive.file") || !strings.Contains(u, "state=golf-to-calendar") {
		t.Fatalf("auth_url %q", u)
	}
}
