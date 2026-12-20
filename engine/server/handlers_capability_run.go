package server

// handlers_capability_run.go — a want's capability done, not only asked:
//
//	POST /api/v1/wants/{id}/capabilities/{name}/run  {"question"?: "3"} → {"said"}
//
// What a card's button does (Gmail's 既読, 全部既読), the same as the robot's
// use_capability and a visitor's offer taken: the type's own code
// (mywant.RegisterCapabilityAction), else its skill, else a standard action
// (restart). Done, the want looks again, so what it changed shows.

import (
	"context"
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
	if fn, ok := mywant.CapabilityActionFor(want.Metadata.Type, name); ok {
		ctx, cancel := context.WithTimeout(context.Background(), capSkillTimeout)
		defer cancel()
		said, err := fn(ctx, want, question)
		if err != nil {
			return "", err
		}
		// What it changed, looked at again.
		if err := s.backend("POST", "/api/v1/wants/"+want.Metadata.ID+"/restart", nil, nil); err != nil {
			log.Printf("[capability] %s ran %s but could not look again: %v", want.Metadata.Name, name, err)
		}
		return said, nil
	}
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
		s.JSONError(w, r, http.StatusBadRequest, "Not done", err.Error())
		return
	}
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
