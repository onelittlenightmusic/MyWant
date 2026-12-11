package server

import (
	"encoding/json"
	"net/http"
	"testing"

	mywant "mywant/engine/core"
)

func conversationOf(t *testing.T, s *Server, want string) []map[string]any {
	t.Helper()
	rec := patchTestDo(t, s, "GET", "/api/v1/wants/"+want+"/conversation", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("conversation: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Lines []map[string]any `json:"lines"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Lines
}

func lineKinds(lines []map[string]any) []string {
	var k []string
	for _, l := range lines {
		k = append(k, l["kind"].(string))
	}
	return k
}

func TestChatIsKeptInTheOneStore(t *testing.T) {
	s := askTestServer(t)
	w := inquiryTestWant(t, s, "talker", []mywant.WantCapabilityDef{
		{Name: "list", Description: "一覧を答えられる", Returns: &mywant.WantCapabilityReturns{From: "items"}},
	}, nil)
	// A chat from before the store: moved in the first time it is touched.
	w.StoreState("cc_messages", []any{map[string]any{"sender": "user", "text": "前の質問", "timestamp": "2026-12-01T09:00:00Z"}})
	w.StoreState("cc_responses", []any{map[string]any{"text": "前の答え", "timestamp": "2026-12-01T09:00:05Z"}})

	mywant.AddChatMessage(w, map[string]any{"sender": "user", "text": "こんにちは"})
	mywant.AddChatResponse(w, map[string]any{"text": "はい、こんにちは", "subtype": "fm"})
	if m := mywant.GetState[[]any](w, "cc_messages", nil); len(m) != 2 || m[0].(map[string]any)["text"] != "前の質問" {
		t.Fatalf("messages view %v", m)
	}
	if r := mywant.GetState[[]any](w, "cc_responses", nil); len(r) != 2 || r[1].(map[string]any)["subtype"] != "fm" {
		t.Fatalf("responses view %v", r)
	}

	// The latest answer amended (its cards, once known).
	if !mywant.AmendLastChatResponse(w, func(e map[string]any) bool { e["cards"] = []any{"x"}; return true }) {
		t.Fatal("not amended")
	}
	if r := mywant.GetState[[]any](w, "cc_responses", nil); r[1].(map[string]any)["cards"] == nil {
		t.Fatalf("amend not in view %v", r)
	}

	// Asked by its capability: the question and the answer kept too.
	w.StoreState("items", []any{map[string]any{"id": "a"}})
	if _, err := mywant.InquireBy(w, "list", mywant.AnswerWant, "talker"); err != nil {
		t.Fatal(err)
	}

	lines := conversationOf(t, s, "talker")
	got := lineKinds(lines)
	want := []string{"chat-message", "chat-response", "chat-message", "chat-response", "inquiry", "answer"}
	if len(got) != len(want) {
		t.Fatalf("kinds %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kinds %v, want %v", got, want)
		}
	}
	// An answer names what it answers.
	resp := lines[3]["murmur"].(map[string]any)["spec"].(map[string]any)
	msg := lines[2]["murmur"].(map[string]any)["metadata"].(map[string]any)
	if resp["replyTo"] != msg["id"] {
		t.Fatalf("response replies to %v, message is %v", resp["replyTo"], msg["id"])
	}
	if lines[3]["mine"] != true || lines[2]["mine"] != false {
		t.Fatal("mine")
	}

	// Started afresh: the view empty, what was said still in the store.
	mywant.ResetChat(w)
	if m := mywant.GetState[[]any](w, "cc_messages", nil); len(m) != 0 {
		t.Fatalf("view after reset %v", m)
	}
	if n := len(conversationOf(t, s, "talker")); n != 6 {
		t.Fatalf("conversation after reset %d", n)
	}
}
