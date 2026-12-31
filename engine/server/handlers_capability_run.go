package server

// handlers_capability_run.go — a want's capability done, not only asked:
//
//	POST /api/v1/wants/{id}/capabilities/{name}/run  {"question"?: "3"} → {"said"}
//
// What a card's button does (Gmail's 既読, 全部既読), the same as the robot's
// use_capability and a visitor's offer taken: its skill, run for the want
// (runCapabilitySkill: what it did said, its state changed, the want looked
// at again when it asks), else a standard action (restart).

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
	ws "github.com/onelittlenightmusic/want-spec"
)

// runCapabilityAction does want's capability name, asked in words.
func (s *Server) runCapabilityAction(want *mywant.Want, name, question string) (string, error) {
	if s.wantTypeLoader != nil {
		if def := s.wantTypeLoader.GetDefinition(want.Metadata.Type); def != nil {
			for _, c := range def.Capabilities {
				if c.Name != name || strings.TrimSpace(c.Skill) == "" {
					continue
				}
				dir := ""
				if o := s.wantTypeLoader.GetOrigin(want.Metadata.Type); o != nil && o.Path != "" {
					dir = filepath.Dir(o.Path)
				}
				return s.runCapabilitySkill(wantCap{want: want, def: c, dir: dir}, question)
			}
		}
	}
	if std, ok := stdCapNamed(name); ok && std.Action != "" {
		return stdActions[std.Action](s, want, map[string]string{})
	}
	return "", fmt.Errorf("%s has no capability %q that is done (only asked)", want.Metadata.Name, name)
}

func (s *Server) runWantCapability(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	want := s.findWantByIDOrName(vars["id"])
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	var body struct {
		Question string `json:"question"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	said, err := s.runCapabilityAction(want, vars["name"], body.Question)
	if err != nil {
		// Kept, for whoever wonders why a card's button did nothing.
		log.Printf("[capability] %s %s %q: not done — %v", want.Metadata.Name, vars["name"], body.Question, err)
		s.JSONError(w, r, http.StatusBadRequest, "Not done", err.Error())
		return
	}
	log.Printf("[capability] %s %s %q: %s", want.Metadata.Name, vars["name"], body.Question, said)
	// Run by a character in its own name (?as=): what it was asked to do,
	// kept in its story (counted into its bond as asked).
	if as := strings.TrimSpace(r.URL.Query().Get("as")); as != "" {
		if _, ok := mywant.GetCharacter(as); ok {
			story.add(ws.StoryEvent{Character: as, Kind: storyKindCharacterTool, To: storyWantPlace(want),
				Detail: map[string]string{"capability": vars["name"]}})
		}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"said": said})
}
