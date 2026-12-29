package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"

	mywant "mywant/engine/core"
)

type slotEvent struct {
	kind string
	n    wantNotice
	read struct {
		Slots []string `json:"slots"`
	}
}

// slotEvents is what was sent of the slots while do ran.
func slotEvents(t *testing.T, do func()) []slotEvent {
	t.Helper()
	ch, cancel := globalSSEHub.subscribe()
	defer cancel()
	do()
	var out []slotEvent
	for {
		select {
		case msg := <-ch:
			kind := strings.TrimPrefix(strings.SplitN(msg, "\n", 2)[0], "event: ")
			if kind != noticeEvent && kind != noticeReadEvent {
				continue
			}
			data := strings.TrimSpace(msg[strings.Index(msg, "data: ")+6:])
			e := slotEvent{kind: kind}
			if kind == noticeEvent {
				_ = json.Unmarshal([]byte(data), &e.n)
			} else {
				_ = json.Unmarshal([]byte(data), &e.read)
			}
			out = append(out, e)
		case <-time.After(200 * time.Millisecond):
			return out
		}
	}
}

func slotTestServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	forgetNoticeStore()
	slotsSent.Lock()
	slotsSent.last, slotsSent.ids = nil, nil
	slotsSent.Unlock()
	s := &Server{notifications: noticeStore()}
	s.notifications.OnChange(s.noticeChanged)
	t.Cleanup(func() { s.notifications.OnChange(nil) })
	return s
}

// A character's new word rewrites its one notification.
func TestSpeakerSlotRewritten(t *testing.T) {
	s := slotTestServer(t)
	_ = s
	got := slotEvents(t, func() {
		noteNotice(noticeRecord{ID: "c1", Character: "chr-caddie", Text: "次は 7 番"})
		noteNotice(noticeRecord{ID: "c2", Character: "chr-caddie", Text: "風が強い"})
	})
	if len(got) != 2 || got[0].n.Slot != "from:chr-caddie" || got[1].n.Slot != got[0].n.Slot || got[1].n.Body != "風が強い" || got[1].n.ID != "c2" {
		t.Fatalf("events %+v", got)
	}
	// A rating changes nothing shown: nothing sent again.
	if again := slotEvents(t, func() { _ = noticeStore().Rate("c2", "up", time.Now().Format(time.RFC3339), "", "") }); len(again) != 0 {
		t.Fatalf("sent again %+v", again)
	}
}

// What a character heard gathers in its slot, newest first, four at most; read
// once, the slot is read as one and taken down.
func TestHeardSlotGathersAndIsReadAsOne(t *testing.T) {
	s := slotTestServer(t)
	got := slotEvents(t, func() {
		for i, text := range []string{"晴れ", "未読 1 通", "空いた", "雨になる", "未読 3 通"} {
			want := []string{"天気", "Gmail", "ゴルフ", "天気", "Gmail"}[i]
			noteNotice(noticeRecord{ID: "h" + string(rune('1'+i)), WantID: "w-" + want, Want: want, Text: text, Hearers: []string{"me"}})
		}
		noteNotice(noticeRecord{ID: "x1", WantID: "w", Want: "他", Text: "他の人", Hearers: []string{"other"}})
	})
	var mine []wantNotice
	for _, e := range got {
		if e.kind == noticeEvent && e.n.Slot == "heard:me" {
			mine = append(mine, e.n)
		}
	}
	last := mine[len(mine)-1]
	if len(mine) != 5 || last.For != "me" || last.Character != "me" || len(last.Lines) != heardLines || last.Lines[0] != "未読 3 通" || last.Lines[1] != "天気：雨になる" || last.ID != "h5" {
		t.Fatalf("heard %+v", last)
	}
	read := slotEvents(t, func() {
		r := mux.SetURLVars(httptest.NewRequest("POST", "/api/v1/notices/h5/read", strings.NewReader(`{"how":"opened"}`)), map[string]string{"id": "h5"})
		s.readNotice(httptest.NewRecorder(), r)
	})
	took := false
	for _, e := range read {
		if e.kind == noticeReadEvent && len(e.read.Slots) == 1 && e.read.Slots[0] == "heard:me" {
			took = true
		}
		if e.kind == noticeEvent && e.n.Slot == "heard:me" {
			t.Fatalf("heard slot sent again after read: %+v", e.n)
		}
	}
	if !took {
		t.Fatalf("heard slot not taken down: %+v", read)
	}
	if n, ok := s.composeSlot("heard:other"); !ok || n.Body != "他の人" {
		t.Fatal("another's heard slot read too")
	}
}

// The robot's slot holds the question with its choices; answered from the
// notification, it holds what was done, quietly.
func TestRobotSlotAsksAndIsAnswered(t *testing.T) {
	s := askTestServer(t)
	forgetNoticeStore()
	slotsSent.Lock()
	slotsSent.last, slotsSent.ids = nil, nil
	slotsSent.Unlock()
	s.notifications = noticeStore()
	s.notifications.OnChange(s.noticeChanged)
	t.Cleanup(func() { s.notifications.OnChange(nil) })
	w := inquiryTestWant(t, s, "asker", nil, nil)
	var ask wantNotice
	got := slotEvents(t, func() {
		s.askPerson(w, "予約", []mywant.Proposal{{Ask: "どの店舗？", Choices: []mywant.ProposalChoice{appendTo("北新宿店"), appendTo("中野新橋店")}, Recommended: []string{"北新宿店"}}})
	})
	for _, e := range got {
		if e.kind == noticeEvent && e.n.Slot == robotSlot {
			ask = e.n
		}
	}
	if ask.Ask == "" || strings.Join(ask.Choices, ",") != "北新宿店,中野新橋店,お任せ" || ask.Quiet {
		t.Fatalf("ask %+v", ask)
	}
	var done wantNotice
	got = slotEvents(t, func() {
		r := httptest.NewRequest("POST", "/api/v1/asks/answer", strings.NewReader(`{"id":"`+ask.Ask+`","choice":"中野新橋店"}`))
		rec := httptest.NewRecorder()
		s.postAskAnswer(rec, r)
		if rec.Code != 200 {
			t.Fatalf("answer %d %s", rec.Code, rec.Body.String())
		}
	})
	for _, e := range got {
		if e.kind == noticeEvent && e.n.Slot == robotSlot {
			done = e.n
		}
	}
	if !done.Quiet || len(done.Choices) != 0 || !strings.Contains(done.Body, "中野新橋店") {
		t.Fatalf("done %+v", done)
	}
}

// Slack: a slot is one message — posted once, rewritten after, marked read
// when emptied; several changes within the settle sent once.
func TestSlackSlotPostedThenUpdated(t *testing.T) {
	var calls []string
	var texts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, strings.TrimPrefix(r.URL.Path, "/"))
		texts = append(texts, fmt.Sprint(body["text"]))
		_, _ = w.Write([]byte(`{"ok":true,"ts":"111.222"}`))
	}))
	defer srv.Close()
	old := slackAPI
	slackAPI = srv.URL + "/"
	defer func() { slackAPI = old }()
	s := slotTestServer(t)
	t.Setenv("MYWANT_SLACK_BOT_TOKEN", "xoxb-test")
	t.Setenv("MYWANT_SLACK_CHANNEL", "C1")
	slackOut.Lock()
	slackOut.rows, slackOut.loaded = nil, false
	slackOut.Unlock()

	noteNotice(noticeRecord{ID: "s1", Character: "chr-caddie", Text: "一"})
	noteNotice(noticeRecord{ID: "s2", Character: "chr-caddie", Text: "二"})
	flushSlack()
	noteNotice(noticeRecord{ID: "s3", Character: "chr-caddie", Text: "三"})
	flushSlack()
	r := mux.SetURLVars(httptest.NewRequest("POST", "/api/v1/notices/s3/read", strings.NewReader(`{"how":"opened"}`)), map[string]string{"id": "s3"})
	s.readNotice(httptest.NewRecorder(), r)
	flushSlack()
	got := strings.Join(calls, ",")
	if got != "chat.postMessage,chat.update,chat.update" || !strings.HasSuffix(texts[0], "二") || !strings.HasSuffix(texts[1], "三") || texts[2] != "✓ 既読" {
		t.Fatalf("calls %s texts %q", got, texts)
	}
}
