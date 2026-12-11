package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

func a2aCall(t *testing.T, s *Server, method string, params any, header map[string]string) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req := httptest.NewRequest("POST", "/a2a", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %s", method, rec.Body.String())
	}
	return out
}

func taskOf(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	res, _ := out["result"].(map[string]any)
	task, _ := res["task"].(map[string]any)
	if task == nil {
		t.Fatalf("no task: %v", out)
	}
	return task
}

func stateOf(task map[string]any) string {
	return task["status"].(map[string]any)["state"].(string)
}

func TestA2AAnswersAndHearsOnlyWhatIsOpened(t *testing.T) {
	s := askTestServer(t)
	saved, savedLong := a2aReplyWait, a2aLongWait
	a2aReplyWait, a2aLongWait = 200*time.Millisecond, 3*time.Second
	t.Cleanup(func() { a2aReplyWait, a2aLongWait = saved, savedLong })

	golf := inquiryTestWant(t, s, "golf", []mywant.WantCapabilityDef{
		{Name: "reservations", Description: "これからのゴルフの予約の一覧を答えられる",
			Returns: &mywant.WantCapabilityReturns{From: "reservations", Labels: map[string]string{"time": "datetime_rfc3339", "place": "store"}}},
	}, map[string]string{"aliases": "ゴルフ,ゴルフの予約"})
	golf.StoreState("reservations", []any{map[string]any{"datetime_rfc3339": "2026-12-14T09:00:00+09:00", "store": "北新宿店"}})
	memo := inquiryTestWant(t, s, "memo", nil, nil)
	ask := func(text string, meta map[string]any) map[string]any {
		return taskOf(t, a2aCall(t, s, "SendMessage", map[string]any{
			"message": map[string]any{"messageId": "m1", "role": "ROLE_USER", "parts": []any{map[string]any{"text": text}}, "metadata": meta},
		}, map[string]string{"A2A-Version": "1.0"}))
	}

	// Nothing opened: rejected, nothing to ask.
	if st := stateOf(ask("ゴルフの予約は？", nil)); st != taskRejected {
		t.Fatalf("nothing opened: %s", st)
	}

	out := []string{"reservations"}
	golf.Spec.Answer = &mywant.AnswerSpec{Outside: &out}
	memo.Spec.Hear = []mywant.HearSpec{{Type: mywant.HearOutside}}

	// By its words: the one skill they name.
	task := ask("ゴルフの予約は？", nil)
	if stateOf(task) != taskCompleted {
		t.Fatalf("answer: %v", task)
	}
	parts := task["artifacts"].([]any)[0].(map[string]any)["parts"].([]any)
	items := parts[0].(map[string]any)["data"].(map[string]any)["items"].([]any)
	if len(items) != 1 || !strings.Contains(parts[1].(map[string]any)["text"].(string), "12月14日") {
		t.Fatalf("answer parts %v", parts)
	}

	// Told, by its skill id: heard by the want as a murmur from Outside —
	// and waited on, the want not having answered yet.
	told := ask("牛乳を買う", map[string]any{"skillId": "memo#hear"})
	if stateOf(told) != taskWorking || told["metadata"].(map[string]any)["murmurId"] == "" {
		t.Fatalf("tell: %v", told)
	}
	tid := told["id"].(string)
	get := func() map[string]any {
		return a2aCall(t, s, "GetTask", map[string]any{"id": tid}, nil)["result"].(map[string]any)
	}
	// The want asks the person first: the task waits on them, the question shown.
	s.askPerson(memo, "牛乳", []mywant.Proposal{{Ask: "買い物リストに足しますか？", Action: mywant.ProposeAppend, Field: "log", Value: "牛乳"}})
	if g := get(); stateOf(g) != taskInputRequired {
		t.Fatalf("asking: %v", g)
	}
	// Answered: what was done is the task's answer.
	if _, ok := s.askReply("はい"); !ok {
		t.Fatal("answer not taken")
	}
	if g := get(); stateOf(g) != taskCompleted || !strings.Contains(fmt.Sprint(g["status"]), "にしました") {
		t.Fatalf("answered: %v", g)
	}
	// Told again, nobody answering: told all the same once the wait is over.
	again := ask("卵も", map[string]any{"skillId": "memo#hear"})
	againID := again["id"].(string)
	deadline := time.Now().Add(5 * time.Second)
	for {
		g := a2aCall(t, s, "GetTask", map[string]any{"id": againID}, nil)["result"].(map[string]any)
		if stateOf(g) == taskCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never ended: %v", g)
		}
		time.Sleep(200 * time.Millisecond)
	}

	// Words that name neither: rejected with the skills listed.
	vague := ask("こんにちは", nil)
	if stateOf(vague) != taskRejected || !strings.Contains(vague["status"].(map[string]any)["message"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"].(string), "golf#reservations") {
		t.Fatalf("vague: %v", vague)
	}

	// The task kept: got, not cancelable.
	id := task["id"].(string)
	got := a2aCall(t, s, "GetTask", map[string]any{"id": id}, nil)
	if got["result"].(map[string]any)["id"] != id {
		t.Fatalf("get: %v", got)
	}
	if e := a2aCall(t, s, "CancelTask", map[string]any{"id": id}, nil)["error"].(map[string]any); int(e["code"].(float64)) != a2aTaskNotCancelable {
		t.Fatalf("cancel: %v", e)
	}
	if e := a2aCall(t, s, "GetTask", map[string]any{"id": "nope"}, nil)["error"].(map[string]any); int(e["code"].(float64)) != a2aTaskNotFound {
		t.Fatalf("not found: %v", e)
	}
	if e := a2aCall(t, s, "Frobnicate", map[string]any{}, nil)["error"].(map[string]any); int(e["code"].(float64)) != rpcMethodNotFound {
		t.Fatalf("method: %v", e)
	}
	if e := a2aCall(t, s, "GetTask", map[string]any{"id": id}, map[string]string{"A2A-Version": "2.0"})["error"].(map[string]any); int(e["code"].(float64)) != a2aVersionNotSupported {
		t.Fatalf("version: %v", e)
	}
	if list := a2aCall(t, s, "ListTasks", map[string]any{}, nil)["result"].(map[string]any); len(list["tasks"].([]any)) < 3 {
		t.Fatalf("list: %v", list)
	}
}

func TestMouthAnswerSince(t *testing.T) {
	s := askTestServer(t)
	mouth := inquiryTestWant(t, s, "chat-x", nil, nil)
	since := time.Now()
	mouth.StoreState("cc_responses", []any{
		map[string]any{"text": "前の話", "timestamp": since.Add(-time.Minute).Format(time.RFC3339)},
	})
	if got := s.mouthAnswerSince(mouth.Metadata.ID, since); got != "" {
		t.Fatalf("an answer from before: %q", got)
	}
	mouth.StoreState("cc_responses", []any{
		map[string]any{"text": "前の話", "timestamp": since.Add(-time.Minute).Format(time.RFC3339)},
		map[string]any{"text": "いいですね", "timestamp": since.Add(time.Second).Format(time.RFC3339)},
	})
	if got := s.mouthAnswerSince(mouth.Metadata.ID, since); got != "いいですね" {
		t.Fatalf("the mind's answer: %q", got)
	}
}
