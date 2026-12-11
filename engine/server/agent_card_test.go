package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mywant "mywant/engine/core"
)

func TestAgentCardShowsOnlyWhatIsOpenedToTheOutside(t *testing.T) {
	s := askTestServer(t)
	golf := inquiryTestWant(t, s, "golf", []mywant.WantCapabilityDef{
		{Name: "reservations", Description: "これからのゴルフの予約の一覧を答えられる — いつ・どの店舗",
			Returns: &mywant.WantCapabilityReturns{From: "reservations", Labels: map[string]string{"time": "t", "place": "p"}}},
		{Name: "rounds", Description: "これまでのラウンドを調べられる", Reads: []string{"answers"}},
		{Name: "remind", Description: "困りごと", Attends: []string{"notify"}},
	}, nil)
	note := inquiryTestWant(t, s, "memo", nil, nil)

	card := func(path string, basic bool) (int, agentCard) {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "board.example"
		req.Header.Set("X-Forwarded-Proto", "https")
		if basic {
			req.Header.Set("Authorization", "Basic eDp5")
		}
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		var c agentCard
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		return rec.Code, c
	}

	// Nothing opened: a card with no skills; a want's own card, none.
	if code, c := card("/.well-known/agent-card.json", false); code != http.StatusOK || len(c.Skills) != 0 {
		t.Fatalf("nothing opened: %d %+v", code, c.Skills)
	}
	if code, _ := card("/a2a/wants/golf/agent-card.json", false); code != http.StatusNotFound {
		t.Fatalf("want card with nothing opened: %d", code)
	}

	out := []string{"reservations"}
	golf.Spec.Answer = &mywant.AnswerSpec{Outside: &out}
	note.Spec.Hear = []mywant.HearSpec{{Type: mywant.HearOutside, Timings: []string{"text", "url"}}}

	code, c := card("/.well-known/agent-card.json", true)
	if code != http.StatusOK || len(c.Skills) != 2 {
		t.Fatalf("card %d %+v", code, c.Skills)
	}
	ans, hear := c.Skills[0], c.Skills[1]
	if ans.ID != "golf#reservations" || ans.Name != "これからのゴルフの予約の一覧" || ans.OutputModes[0] != "application/json" ||
		!strings.Contains(strings.Join(ans.Tags, ","), "time") {
		t.Fatalf("answer skill %+v", ans)
	}
	if hear.ID != "memo#hear" || strings.Join(hear.InputModes, ",") != "text/plain,text/uri-list" {
		t.Fatalf("hear skill %+v", hear)
	}
	if c.SupportedInterfaces[0].URL != "https://board.example/a2a" || c.SupportedInterfaces[0].ProtocolVersion != "1.0" {
		t.Fatalf("interface %+v", c.SupportedInterfaces)
	}
	if c.SecuritySchemes["basicAuth"].HTTPAuthSecurityScheme == nil || len(c.SecurityRequirements) != 1 {
		t.Fatalf("security %+v %+v", c.SecuritySchemes, c.SecurityRequirements)
	}
	// Asked without credentials (a local server): no security said.
	if _, c := card("/.well-known/agent-card.json", false); c.SecuritySchemes != nil {
		t.Fatal("security on a card asked without credentials")
	}
	// One want's card: its skills alone.
	if code, c := card("/a2a/wants/golf/agent-card.json", false); code != http.StatusOK || len(c.Skills) != 1 || c.Name != "golf" {
		t.Fatalf("golf's card %d %+v", code, c)
	}
}
