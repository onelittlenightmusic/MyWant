package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	mywant "mywant/engine/core"
)

func TestCharacterMouthAnswersWhoTheyAre(t *testing.T) {
	s := askTestServer(t)
	rec := patchTestDo(t, s, "POST", "/api/v1/characters", map[string]any{"metadata": map[string]any{"name": "Hana"}, "spec": map[string]any{"avatar": "🦊", "color": "#f97316"}})
	if rec.Code >= 300 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var c mywant.Character
	for _, x := range mywant.ListCharacters() {
		if x.Name == "Hana" {
			c = x
		}
	}
	if c.ID == "" {
		t.Fatal("no character")
	}
	var mouth *mywant.Want
	for i := 0; i < 150 && mouth == nil; i++ {
		mouth = s.findWantByIDOrName(characterChatWantName(c.ID))
		time.Sleep(20 * time.Millisecond)
	}
	if mouth == nil {
		t.Fatal("no mouth")
	}
	if rec := patchTestDo(t, s, "PUT", "/api/v1/characters/"+c.ID+"/about", map[string]any{"about": "盤面の案内役。乗り換えが得意"}); rec.Code != http.StatusOK {
		t.Fatalf("about: %d %s", rec.Code, rec.Body.String())
	}
	// A general update (name, colour) keeps who they say they are.
	if rec := patchTestDo(t, s, "POST", "/api/v1/characters/apply", map[string]any{"metadata": map[string]any{"id": c.ID}, "spec": map[string]any{"color": "#000000"}}); rec.Code != http.StatusOK {
		t.Fatalf("update: %d", rec.Code)
	}
	got, err := mywant.Inquire(mouth, "about")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].Labels["title"] != "Hana" {
		t.Fatalf("items %+v", got.Items)
	}
	v, _ := got.Items[0].Value.(map[string]any)
	if !strings.Contains(v["about"].(string), "案内役") {
		t.Fatalf("about lost: %+v", v)
	}
}
