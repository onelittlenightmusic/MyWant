package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// handleRobotInitiative hands the robot an event now, and answers with what it
// decided and did — to try a capability without waiting for a want's news or
// a quiet (robot_initiative.go).
//
//	POST /api/v1/robot/initiative {"event": "output", "want": "smartgolf-available"}
//	POST /api/v1/robot/initiative {"event": "idle"}
//
// An output event says the want's latest notice, unless "message" is given;
// "fresh": true forgets the robot's last remark first.
func (s *Server) handleRobotInitiative(w http.ResponseWriter, r *http.Request) {
	ri := s.initiative
	if ri == nil {
		httpError(w, "the robot's initiative is off (MYWANT_ROBOT_INITIATIVE=1)", http.StatusConflict)
		return
	}
	var req struct {
		Event   string `json:"event"`
		Want    string `json:"want"`
		Message string `json:"message"`
		// Fresh: as if the robot had not spoken unasked yet — to show one
		// capability after another without the gap between remarks.
		Fresh bool `json:"fresh"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err.Error(), http.StatusBadRequest)
		return
	}
	ev := initiativeEvent{Kind: req.Event, Message: req.Message, At: time.Now(), Injected: true}
	switch req.Event {
	case initiativeIdle:
	case initiativeOutput:
		want := s.findWantByIDOrName(req.Want)
		if want == nil {
			httpError(w, "no want "+req.Want, http.StatusNotFound)
			return
		}
		ev.WantID, ev.WantName, ev.WantType = want.Metadata.ID, want.Metadata.Name, want.Metadata.Type
		if ev.Message == "" {
			if entries, _ := s.notifications.ForWant(want.Metadata.ID, 1); len(entries) > 0 {
				ev.Message = entries[0].Message
			}
		}
	default:
		httpError(w, `event is "output" or "idle"`, http.StatusBadRequest)
		return
	}
	if req.Fresh {
		ri.mu.Lock()
		ri.lastSpoke = time.Time{}
		ri.mu.Unlock()
	}
	robotWriteJSON(w, s.robotTakeInitiative(ri, ev))
}

// handleRobotInitiativeStatus says where the robot's learning stands.
//
//	GET /api/v1/robot/initiative
func (s *Server) handleRobotInitiativeStatus(w http.ResponseWriter, r *http.Request) {
	robotWriteJSON(w, s.initiativeStatus())
}

// handleRobotInitiativeLabel is the person's own word on a decision: whether
// it was worth saying. It wins over the outcome's (robot_initiative_learn.go).
//
//	POST /api/v1/robot/initiative/label {"id": "init-…", "interrupt": "talk" | "wait"}
//
// talk is "it was news to me", wait "it was not" — the news question's label.
func (s *Server) handleRobotInitiativeLabel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID        string `json:"id"`
		Interrupt string `json:"interrupt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" ||
		(req.Interrupt != "talk" && req.Interrupt != "wait") {
		httpError(w, `want {"id", "interrupt": "talk" | "wait"}`, http.StatusBadRequest)
		return
	}
	gold := "routine"
	if req.Interrupt == "talk" {
		gold = "news"
	}
	l := initiativeLabel{ID: req.ID, At: time.Now().Format(time.RFC3339), Gold: map[string]string{newsQuestionID: gold},
		By: "person", Reason: "the person said so"}
	if err := appendJSONLine(initiativeHomeFile("robot-initiative-labels.jsonl"), l); err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	robotWriteJSON(w, l)
}

// handleRobotInitiativeRetrain trains again now, without waiting for the count.
//
//	POST /api/v1/robot/initiative/retrain
func (s *Server) handleRobotInitiativeRetrain(w http.ResponseWriter, r *http.Request) {
	if s.initiative == nil || !s.robotRetrain(s.initiative, len(initiativeLabels())) {
		httpError(w, "no worker that can train has asked lately, or a training is under way", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	robotWriteJSON(w, map[string]any{"training": true})
}

// handleRobotOfferReply answers the robot's offer as a reply in the chat
// would (はい / いいえ…) — for a client with buttons, and for trying it.
//
//	POST /api/v1/robot/offer/reply {"said": "はい"}
func (s *Server) handleRobotOfferReply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Said string `json:"said"`
		// The offer answered: one of resolveOfferPrefix is which of two or
		// three a request was (magic_resolve.go), asked of who.
		ID  string `json:"id,omitempty"`
		Who string `json:"who,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(req.ID, askOfferPrefix) {
		// A want's question, asked by the robot (asks.go).
		s.robotAsked(req.Said, "")
		answer, ok := s.askReply(req.Said)
		if !ok {
			httpError(w, "that question is no longer waiting, or that is no answer to it", http.StatusConflict)
			return
		}
		if answer != "" {
			s.sayTurnAnswer(answer, nil, nil, "")
		}
		robotWriteJSON(w, map[string]string{"answer": answer})
		return
	}
	if strings.HasPrefix(req.ID, resolveOfferPrefix) {
		if !resolveWaitingFor(req.Who) {
			s.clearResolveOffer()
			httpError(w, "that question is no longer waiting", http.StatusConflict)
			return
		}
		// Said in the chat as the person's reply, and done as one typed.
		s.robotAsked(req.Said, "")
		answer, card, _, ok := s.magicSentenceDoBy(req.Said, "", "", req.Who)
		if !ok {
			httpError(w, "that is none of the ones asked", http.StatusConflict)
			return
		}
		var cards []robotCard
		if card != nil {
			cards = []robotCard{*card}
		}
		s.sayTurnAnswer(answer, cards, nil, "")
		robotWriteJSON(w, map[string]string{"answer": answer})
		return
	}
	answer, ok := s.robotOfferReply(req.Said)
	if !ok {
		httpError(w, "no offer waiting, or that is no reply to one", http.StatusConflict)
		return
	}
	s.sayTurnAnswer(answer, nil, nil, "") // the chat, the bubble and the conversation
	robotWriteJSON(w, map[string]string{"answer": answer})
}

// handleRobotSuggestions is what the robot would offer now, as pills for a
// chat just opened (robot_suggest.go).
//
//	GET /api/v1/robot/suggestions[?fresh=1][&max=<n>]
//
// fresh=1 (a ↻ pressed) works them out again, the same situation or not;
// max is how many pills (3, the chat's; up to 6, the widget's cards).
func (s *Server) handleRobotSuggestions(w http.ResponseWriter, r *http.Request) {
	max, _ := strconv.Atoi(r.URL.Query().Get("max"))
	robotWriteJSON(w, s.robotSuggestionsNow(r.URL.Query().Get("fresh") == "1", max))
}

// handleRobotSuggestionTake notes the pill pressed and hands back its words,
// for the client to send to the robot's chat as any question.
//
//	POST /api/v1/robot/suggestions/{id} → {"pill": "いつもの中野坂上の天気"}
func (s *Server) handleRobotSuggestionTake(w http.ResponseWriter, r *http.Request) {
	pill, ok := s.takeSuggestion(mux.Vars(r)["id"])
	if !ok {
		httpError(w, "no such pill shown lately", http.StatusConflict)
		return
	}
	robotWriteJSON(w, map[string]string{"pill": pill})
}
