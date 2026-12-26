package server

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// What became of a murmur is kept with when: shown on the board and on a
// device (the first time of each), read near the person or opened, rated.
func TestMurmurMeasures(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &Server{notifications: &NotificationStore{path: filepath.Join(t.TempDir(), "notifications.yaml")}}
	now := time.Now().Format(time.RFC3339)
	old := time.Now().Add(-60 * 24 * time.Hour).Format(time.RFC3339)
	for _, e := range []NotificationEntry{
		{ID: "n1", At: now, Message: "secret words", Kind: "alert", TargetType: "want", TargetID: "w1"},
		{ID: "n2", At: now, Message: "空いた", Kind: "alert", TargetType: "want", TargetID: "w2"},
	} {
		if err := s.notifications.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	noteNotice(noticeRecord{ID: "n1", At: now, WantID: "w1", WantType: "weather", Text: "secret words", Timings: []string{"answer"}})
	noteNotice(noticeRecord{ID: "n2", At: now, WantID: "w2", WantType: "golf", Text: "空いた"})
	noteNotice(noticeRecord{ID: "n0", At: old, WantID: "w1", Text: "long ago"})
	noteNotice(noticeRecord{ID: "offer", At: now, WantID: "w1", Text: "もう一度？", Labels: map[string]string{"reason": "visitor-offer"}})

	shown := func(body string, code, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.postNoticesShown(w, httptest.NewRequest("POST", "/api/v1/notices/shown", strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
		var got struct{ Shown int }
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if got.Shown != want {
			t.Fatalf("%s: shown %d, want %d", body, got.Shown, want)
		}
	}
	shown(`{"where":"board","wants":["w1","none"]}`, 200, 1)
	shown(`{"where":"board","wants":["w1"]}`, 200, 0) // once a place
	shown(`{"where":"device","ids":["n1","made-up"]}`, 200, 1)
	shown(`{"where":"elsewhere","ids":["n1"]}`, 400, 0)

	read := func(want, query string) {
		r := mux.SetURLVars(httptest.NewRequest("POST", "/api/v1/wants/"+want+"/notifications/read"+query, nil), map[string]string{"id": want})
		s.markWantNotificationsRead(httptest.NewRecorder(), r)
	}
	read("w1", "?by=near")
	read("w1", "") // read already: not read again
	read("w2", "")
	shown(`{"where":"board","wants":["w1"]}`, 200, 0) // read: no longer waiting

	w := httptest.NewRecorder()
	s.listMurmurMeasures(w, httptest.NewRequest("GET", "/api/v1/murmurs/measures", nil))
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("a murmur's words in its measures")
	}
	var got struct{ Measures []murmurMeasure }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Measures) != 2 {
		t.Fatalf("measures: %+v", got.Measures)
	}
	a, b := got.Measures[0], got.Measures[1]
	if a.ID != "n1" || !a.Pushed || a.Shown["board"] == "" || a.Shown["device"] == "" || a.Reads["near"] == "" || a.Reads["opened"] != "" {
		t.Errorf("n1: %+v", a)
	}
	if b.ID != "n2" || b.Reads["opened"] == "" || len(b.Shown) != 0 {
		t.Errorf("n2: %+v", b)
	}
}
