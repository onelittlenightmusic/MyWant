package server

// Who a character is, as their mouth answers it (character_chat's capability
// "about", answered as data from its state profile): their own words first
// (the character's about), then their name, whether they are a robot, their
// mind, where they are at home now, and what they hear. Not the mouth's to
// keep: read from the character each time the mouth is asked
// (core BeforeInquireFunc).
//
//	PUT /api/v1/characters/{id}/about   {about}   who they say they are ("": none)

import (
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"

	mywant "mywant/engine/core"
)

const characterAboutMax = 2000

// characterProfile is who the character is, for their mouth's answer.
func (s *Server) characterProfile(c mywant.Character, mouth *mywant.Want) map[string]any {
	p := map[string]any{"name": c.Name, "robot": mywant.IsRobotCharacter(c)}
	if a := strings.TrimSpace(c.About); a != "" {
		p["about"] = a
	}
	if c.Mind != nil && c.Mind.Agent != "" {
		p["mind"] = c.Mind.Agent
	}
	if home := s.characterHomeAt(c.ID, nil, time.Now()); home.Home != "" {
		p["home"] = home.Home
	}
	var hears []string
	for _, h := range mouth.GetSpec().Hear {
		hears = append(hears, h.Type)
	}
	if len(hears) > 0 {
		p["hears"] = hears
	}
	return p
}

// refreshProfile brings a character's mouth's profile up to date.
func (s *Server) refreshProfile(mouth *mywant.Want) {
	if mouth == nil || mouth.Metadata.Type != characterChatWantType {
		return
	}
	c, ok := mywant.GetCharacter(mouth.GetStringParam("character_id", ""))
	if !ok {
		return
	}
	mouth.StoreState("profile", s.characterProfile(*c, mouth))
}

// PUT /api/v1/characters/{id}/about
func (s *Server) setCharacterAbout(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var req struct {
		About string `json:"about"`
	}
	if err := DecodeRequest(r, &req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	about := strings.TrimSpace(req.About)
	if len([]rune(about)) > characterAboutMax {
		s.JSONError(w, r, http.StatusRequestEntityTooLarge, "about too long", "")
		return
	}
	c, ok := mywant.SetCharacterAbout(id, about)
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Character not found", id)
		return
	}
	s.refreshProfile(s.findWantByIDOrName(characterChatWantName(id)))
	go broadcastSSE("character_changed", id)
	s.JSONResponse(w, http.StatusOK, c)
}
