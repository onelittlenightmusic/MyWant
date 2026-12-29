package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

// inquiryTestWant makes a want and gives it a capability that answers as
// data (its type's definition replaced for this want alone).
func inquiryTestWant(t *testing.T, s *Server, name string, caps []mywant.WantCapabilityDef, labels map[string]string) *mywant.Want {
	t.Helper()
	w := patchTestDo(t, s, "POST", "/api/v1/wants", []map[string]any{{
		"metadata": map[string]any{"name": name, "type": "queue", "labels": labels},
		"spec":     map[string]any{"params": map[string]any{"service_time": 0.1}},
	}})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < 150; i++ {
		// Found as soon as it is added; its type's definition is put on just after.
		if got, ok := s.globalBuilder.FindWantByName(name); ok && got.WantTypeDefinition != nil {
			def := *got.WantTypeDefinition
			def.Capabilities = caps
			got.WantTypeDefinition = &def
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("want never appeared")
	return nil
}

func TestFindAnswerersAndInquire(t *testing.T) {
	s := patchTestServer(t)
	golf := inquiryTestWant(t, s, "smartgolf-check", []mywant.WantCapabilityDef{{
		Name:        "reservations",
		Description: "これからのゴルフの予約の一覧",
		Returns: &mywant.WantCapabilityReturns{From: "reservations", Key: "datetime_rfc3339",
			Labels: map[string]string{"time": "datetime_rfc3339", "place": "store", "title": "ゴルフ {store}"}},
	}}, map[string]string{"aliases": "スマートゴルフ,ゴルフ"})
	golf.StoreState("reservations", []any{map[string]any{"datetime_rfc3339": "2026-12-14T09:00:00+09:00", "store": "北新宿店"}})
	// Answers as data, but with no time: never one for "what is coming".
	inquiryTestWant(t, s, "golf-scores", []mywant.WantCapabilityDef{{
		Name: "scores", Description: "ゴルフのスコア",
		Returns: &mywant.WantCapabilityReturns{From: "scores", Labels: map[string]string{"title": "course"}},
	}}, nil)
	// Has a time, but the words do not name it.
	inquiryTestWant(t, s, "dentist", []mywant.WantCapabilityDef{{
		Name: "appointments", Description: "歯医者の予約",
		Returns: &mywant.WantCapabilityReturns{From: "appointments"},
	}}, nil)

	got, err := s.findAnswerers("ゴルフの予約", []string{"time"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].WantName != "smartgolf-check" || got[0].Capability != "reservations" {
		t.Fatalf("answerers %+v", got)
	}
	// No words: every one that gives a time.
	if all, _ := s.findAnswerers("", []string{"time"}); len(all) != 2 {
		t.Fatalf("all with time %+v", all)
	}
	// Not answered to the wants (spec.answer): not found.
	none := []string{}
	golf.Spec.Answer = &mywant.AnswerSpec{Want: &none}
	if got, _ := s.findAnswerers("ゴルフの予約", []string{"time"}); len(got) != 0 {
		t.Fatalf("found one that answers nobody: %+v", got)
	}
	golf.Spec.Answer = nil

	rec := patchTestDo(t, s, "GET", "/api/v1/answerers?words=ゴルフの予約&labels=time", nil)
	var list struct {
		Answerers []mywant.Answerer `json:"answerers"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Answerers) != 1 {
		t.Fatalf("GET answerers: %d %s", rec.Code, rec.Body.String())
	}

	rec = patchTestDo(t, s, "GET", "/api/v1/wants/smartgolf-check/capabilities/reservations", nil)
	var inq mywant.Inquiry
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &inq) != nil {
		t.Fatalf("GET inquiry: %d %s", rec.Code, rec.Body.String())
	}
	if len(inq.Items) != 1 || inq.Items[0].Labels["title"] != "ゴルフ 北新宿店" || inq.Items[0].Key != "2026-12-14T09:00:00+09:00" {
		t.Fatalf("inquiry %+v", inq)
	}
	if rec := patchTestDo(t, s, "GET", "/api/v1/wants/smartgolf-check/capabilities/nope", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown capability: %d", rec.Code)
	}
}

func TestItemSentence(t *testing.T) {
	it := mywant.ChangeItem{Key: "k", Labels: map[string]string{
		"time": "2026-12-11T20:00:00+09:00", "place": "北新宿店", "title": "ゴルフ 北新宿店/両打席予約(Room02)",
	}}
	if got := itemSentence(it); got != "ゴルフ 北新宿店/両打席予約(Room02)：12月11日(金) 20:00" {
		t.Fatalf("%q", got)
	}
}
