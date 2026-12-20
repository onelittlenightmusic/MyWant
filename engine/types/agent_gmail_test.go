package types

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	. "mywant/engine/core"
)

// fakeGmail is Gmail's API as far as the type asks it.
type fakeGmail struct {
	mu     sync.Mutex
	unread map[string]bool // id → unread
	order  []string        // newest first
	at     map[string]time.Time
	from   map[string]string
	subj   map[string]string
}

func (f *fakeGmail) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("no token: %s", r.URL)
		}
		path := r.URL.Path
		switch {
		case strings.HasPrefix(path, "/labels/"):
			n := 0
			for _, u := range f.unread {
				if u {
					n++
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"messagesUnread": n})
		case path == "/messages" && r.Method == "GET":
			var ms []map[string]string
			for _, id := range f.order {
				if f.unread[id] {
					ms = append(ms, map[string]string{"id": id, "threadId": "t" + id})
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"messages": ms})
		case path == "/messages/batchModify":
			var body struct{ IDs []string }
			json.NewDecoder(r.Body).Decode(&body)
			for _, id := range body.IDs {
				f.unread[id] = false
			}
			w.WriteHeader(204)
		case strings.HasSuffix(path, "/modify"):
			f.unread[strings.TrimSuffix(strings.TrimPrefix(path, "/messages/"), "/modify")] = false
			w.Write([]byte(`{}`))
		case strings.HasPrefix(path, "/messages/"):
			id := strings.TrimPrefix(path, "/messages/")
			json.NewEncoder(w).Encode(map[string]any{
				"id": id, "threadId": "t" + id, "snippet": "…", "internalDate": fmt.Sprint(f.at[id].UnixMilli()),
				"payload": map[string]any{"headers": []map[string]string{{"name": "From", "value": f.from[id]}, {"name": "Subject", "value": f.subj[id]}}},
			})
		default:
			t.Errorf("unexpected %s %s", r.Method, path)
			w.WriteHeader(404)
		}
	})
}

func gmailTestSetup(t *testing.T, now time.Time) (*fakeGmail, *Want) {
	t.Helper()
	f := &fakeGmail{unread: map[string]bool{}, at: map[string]time.Time{}, from: map[string]string{}, subj: map[string]string{}}
	srv := httptest.NewServer(f.handler(t))
	saved := []any{gmailAPIBase, gmailAccess, gmailNow}
	gmailAPIBase = srv.URL
	gmailAccess = func(context.Context, *Want, string) (string, error) { return "tok", nil }
	gmailNow = func() time.Time { return now }
	t.Cleanup(func() {
		srv.Close()
		gmailAPIBase = saved[0].(string)
		gmailAccess = saved[1].(func(context.Context, *Want, string) (string, error))
		gmailNow = saved[2].(func() time.Time)
	})
	def, err := LoadWantTypeDefinition("../bundled/want_types/system/gmail.yaml")
	if err != nil {
		t.Fatal(err)
	}
	w := &Want{Metadata: Metadata{ID: "g1", Name: "gmail", Type: "gmail"}}
	w.WantTypeDefinition = def
	w.SetStateLabels(def)
	return f, w
}

func (f *fakeGmail) add(id, from, subj string, at time.Time) {
	f.order = append([]string{id}, f.order...)
	f.unread[id], f.at[id], f.from[id], f.subj[id] = true, at, from, subj
}

func TestGmailLooksAndDoes(t *testing.T) {
	now := time.Date(2026, 12, 20, 13, 40, 0, 0, time.Local)
	f, w := gmailTestSetup(t, now)
	f.add("m1", "楽天トラベル <travel@rakuten.co.jp>", "ご宿泊の前日になりました", now.Add(-26*time.Hour))
	f.add("m2", `"山田 花子" <hanako@example.com>`, "来週の打ち合わせ", now.Add(-40*time.Minute))
	ctx := context.Background()
	if err := executeGmail(ctx, w); err != nil {
		t.Fatal(err)
	}
	if GetCurrent(w, "gmail_status", "") != "done" || GetCurrent(w, "count", 0) != 2 {
		t.Fatalf("look: %s %v", GetCurrent(w, "summary", ""), GetCurrent(w, "count", 0))
	}
	if GetCurrent(w, "first_sender", "") != "山田 花子" || GetCurrent(w, "first_date", "") != "13:00" || GetCurrent(w, "first_url", "") != gmailWeb+"#all/tm2" {
		t.Fatalf("first: %q %q %q", GetCurrent(w, "first_sender", ""), GetCurrent(w, "first_date", ""), GetCurrent(w, "first_url", ""))
	}
	if GetCurrent(w, "has_new", true) {
		t.Fatal("new on the first look (nothing seen before)")
	}
	// A mail comes: new.
	f.add("m3", "SmartGolf <info@smartgolf.jp>", "ご予約の変更", now.Add(-5*time.Minute))
	executeGmail(ctx, w)
	if !GetCurrent(w, "has_new", false) || GetCurrent(w, "first_subject", "") != "ご予約の変更" {
		t.Fatalf("new: %v %q", GetCurrent(w, "has_new", false), GetCurrent(w, "first_subject", ""))
	}
	// What a golf want said, found in the mail.
	out := gmailHear(HearerInput{Want: HearerWant{State: w.GetAllState()}, Heard: HeardMurmur{FromName: "smartgolf-check-reserved-instance", FromType: "smartgolf_check_reserved"}})
	if !strings.Contains(out.Say, "ご予約の変更") {
		t.Fatalf("heard: %+v", out)
	}
	// Not found: a look again proposed.
	out = gmailHear(HearerInput{Want: HearerWant{State: w.GetAllState()}, Heard: HeardMurmur{FromName: "中野坂上→戸塚", FromType: "transit_search"}})
	if out.Say != "" || len(out.Proposals) != 1 || out.Proposals[0].Action != ProposeRestart {
		t.Fatalf("not found: %+v", out)
	}
	// Its capabilities, done.
	if said, err := gmailMarkRead(ctx, w, "2通目"); err != nil || !strings.Contains(said, "来週の打ち合わせ") || f.unread["m2"] {
		t.Fatalf("mark_read: %q %v", said, err)
	}
	if said, err := gmailMemo(ctx, w, "1: 変更を確かめる"); err != nil || !strings.Contains(said, "ご予約の変更") {
		t.Fatalf("memo: %q %v", said, err)
	}
	if memos := GetCurrent(w, "memos", []any{}); len(memos) != 1 || memos[0].(map[string]any)["note"] != "変更を確かめる" {
		t.Fatalf("memos: %v", memos)
	}
	if said, err := gmailMarkAllRead(ctx, w, ""); err != nil || said != "2通を既読にしました" || f.unread["m1"] || f.unread["m3"] {
		t.Fatalf("mark_all_read: %q %v", said, err)
	}
	if _, err := gmailMarkRead(ctx, w, "9"); err == nil {
		t.Fatal("a mail that is not there marked")
	}
}

func TestGmailWaitsForConsent(t *testing.T) {
	_, w := gmailTestSetup(t, time.Now())
	gmailAccess = func(context.Context, *Want, string) (string, error) { return "", errGoogleConsent }
	if err := executeGmail(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if GetCurrent(w, "gmail_status", "") != "waiting_auth" {
		t.Fatalf("status: %q", GetCurrent(w, "gmail_status", ""))
	}
}
