package server

import (
	"fmt"
	"log"
	"time"

	mywant "mywant/engine/core"
)

// Every character gets a chat want, and never more than one.
//
// The robot has had one since the beginning — the "robot" want is its mouth and
// its chat window at once — and the arrangement is not special to the robot. A
// character with nobody able to send it a message is a character that can only
// be moved, so the want is made with the character rather than arranged for
// afterwards: a character always has a mouth, and nobody has to know that is
// what the want is for.
//
// Named after the character it belongs to, so the webhook URL reads as the
// thing it does: POST /api/v1/webhooks/chat-<characterId>.
const characterChatWantType = "character_chat"

// The one character whose want is not one of these — its coding agent is the
// whole difference. Matches design/robotVoice.ts on the frontend.
const robotCharacterID = "robot"

func characterChatWantName(characterID string) string {
	return "chat-" + characterID
}

// ensureCharacterChatWants creates the missing chat wants for every character
// that has none, and binds each character to its own.
//
// Idempotent and cheap: it looks for the want by name, and a character that
// already has one costs a map lookup. Called on the way up and whenever a
// character is created, which between them covers characters that predate this
// and characters that arrive after it.
func (s *Server) ensureCharacterChatWants() {
	for _, c := range mywant.ListCharacters() {
		// The robot is the one character whose want is not one of these: it has
		// a coding agent inside it, which is the whole difference between them.
		if c.ID == robotCharacterID {
			continue
		}
		s.ensureCharacterChatWant(c.ID)
	}
}

func (s *Server) ensureCharacterChatWant(characterID string) {
	name := characterChatWantName(characterID)
	wantType := s.chatWantTypeOf(characterID)
	if existing := s.findWantByIDOrName(name); existing != nil && existing.Metadata.Type != wantType {
		// A person made a robot, or a robot a person again: the same mouth,
		// of the other type — its chat starts afresh, where it stands kept.
		go s.swapCharacterChatWant(characterID, existing)
		return
	}
	if existing := s.findWantByIDOrName(name); existing != nil {
		// Re-assert the mark as well as the binding. A want that predates this
		// being a system want is still on disk without it, and would be swept
		// away by the next world switch exactly as before.
		existing.Metadata.IsSystemWant = true
		bindCharacterToChatWant(characterID, existing.Metadata.ID)
		return
	}

	want := s.newCharacterChatWant(characterID, wantType, nil)
	if _, err := s.globalBuilder.AddWantsAsyncWithTracking([]*mywant.Want{want}); err != nil {
		log.Printf("[CharacterChat] could not create chat want for %s: %v", characterID, err)
		return
	}
	bindCharacterToChatWant(characterID, name)
	log.Printf("[CharacterChat] created %s (%s)", name, wantType)
}

// chatWantTypeOf is the type of a character's mouth: the robot's for one
// acting as a robot (robot_body.go), a plain chat otherwise.
func (s *Server) chatWantTypeOf(characterID string) string {
	if c, ok := mywant.GetCharacter(characterID); ok && mywant.IsRobotCharacter(*c) {
		return "robot"
	}
	return characterChatWantType
}

// swapCharacterChatWant replaces a character's mouth with one of the other
// type: the old one removed, and once it is gone, the new one made where it
// stood.
func (s *Server) swapCharacterChatWant(characterID string, old *mywant.Want) {
	name := old.Metadata.Name
	at := map[string]string{}
	for _, k := range []string{robotCanvasX, robotCanvasY} {
		if v := old.GetAnnotation(k); v != "" {
			at[k] = v
		}
	}
	if err := s.globalBuilder.QueueWantDelete([]string{old.Metadata.ID}); err != nil {
		log.Printf("[CharacterChat] could not remove %s to change it: %v", name, err)
		return
	}
	for i := 0; i < 50 && s.findWantByIDOrName(name) != nil; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	wantType := s.chatWantTypeOf(characterID)
	want := s.newCharacterChatWant(characterID, wantType, at)
	if _, err := s.globalBuilder.AddWantsAsyncWithTracking([]*mywant.Want{want}); err != nil {
		log.Printf("[CharacterChat] could not make %s again as %s: %v", name, wantType, err)
		return
	}
	bindCharacterToChatWant(characterID, name)
	log.Printf("[CharacterChat] %s is now %s", name, wantType)
}

// newCharacterChatWant is a character's mouth of a type. A robot's is the
// robot's want, with the robot's settings (its model, its timeout) and its
// character's id; it stands at `at` when given, else beside its character.
func (s *Server) newCharacterChatWant(characterID, wantType string, at map[string]string) *mywant.Want {
	name := characterChatWantName(characterID)
	params := map[string]any{"character_id": characterID}
	if wantType == "robot" {
		if robot := s.findWantByIDOrName(robotWantName); robot != nil {
			for _, k := range []string{"provider", "model", "timeout_seconds", "permission_mode", "allowed_tools", "working_dir"} {
				if v, ok := robot.Spec.Params[k]; ok {
					params[k] = v
				}
			}
		}
	}
	// A mind: the agent that answers for the character, required of its
	// mouth (want_agent.go starts it with the want). Its own settings stay
	// on the character (CharacterMind.Params), where the agent reads them.
	var requires []string
	if c, ok := mywant.GetCharacter(characterID); ok && c.Mind != nil && c.Mind.Agent != "" && wantType == characterChatWantType {
		requires = []string{c.Mind.Agent}
	}
	place := map[string]string{canvasLabelNear: characterID}
	if len(at) == 2 {
		place = at
	}
	return &mywant.Want{
		Metadata: mywant.Metadata{
			ID:   name,
			Name: name,
			Type: wantType,
			// A character's mouth belongs to the person, not to the board.
			//
			// Switching worlds tears down every want that is not a system want
			// (see clearNonSystemWants), which is right for the things a world
			// is made of and wrong for this: the person is the same person in
			// every world, and without the mark their chat want was swept away
			// the first time anybody travelled — after which they could not say
			// anything, with nothing on screen to explain why.
			//
			// The same reasoning the robot's own want is held under, and it
			// survives startup for a different reason: the startup filter only
			// reconsiders types listed in system_wants.yaml, and these are not
			// there. They cannot be — there is one per character, and who the
			// characters are is not known until the store is read.
			IsSystemWant: true,
			// Starts beside its character and moves onto them as soon as
			// they are seen (moveCharacterWant). Asking for "near" rather than
			// a coordinate because at creation the character's position is
			// the server's to know, not this call's — see CanvasNearHook.
			Annotations: place,
		},
		Spec: mywant.WantSpec{Params: params, Requires: requires},
	}
}

// bindCharacterToChatWant points a character at its chat want, unless the
// character already points somewhere. A person who has starred a want as their
// aura card said where they wanted to point, and this is not more important
// than that.
func bindCharacterToChatWant(characterID, wantID string) {
	c, ok := mywant.GetCharacter(characterID)
	if !ok || c.AuraCardWantID != "" {
		return
	}
	mywant.SetCharacterAuraCardWant(characterID, wantID)
}

// removeCharacterChatWant tears down the chat want of a character who no longer
// exists.
//
// Deleted through the builder rather than the API path, which refuses on
// purpose: these are protected system wants so that nobody loses their voice by
// accident, and "the person is gone" is the one case where removing it is
// right.
func (s *Server) removeCharacterChatWant(characterID string) {
	name := characterChatWantName(characterID)
	want := s.findWantByIDOrName(name)
	if want == nil {
		return
	}
	if err := s.globalBuilder.QueueWantDelete([]string{want.Metadata.ID}); err != nil {
		log.Printf("[CharacterChat] could not remove %s: %v", name, err)
		return
	}
	log.Printf("[CharacterChat] removed %s", name)
}

// appendToCharacterChat puts what a character said into their own chat want, so
// their card and its chat tab show the conversation.
//
// Saying something and having it appear in your chat window are the same event
// seen twice, and only one of them used to happen: the header bubble and
// `mywant guiex i say` published speech, which the board drew and the speech
// record kept, while the want that IS the character's chat window heard
// nothing. Anybody opening their card found it empty however much they had
// said.
//
// Not called for a message that arrived through the chat want itself — that one
// is already in there, and adding it again would show it twice.
//
// The robot has no chat want: its chat window is its own robot want, and what
// it says there is a reply, not a message to it — see appendToRobotChat.
func (s *Server) appendToCharacterChat(characterID, text string) {
	s.appendToCharacterChatIn(characterID, text, "")
}

// appendToCharacterChatIn is appendToCharacterChat, its line born in the
// trace traceparent names ("" none).
func (s *Server) appendToCharacterChatIn(characterID, text, traceparent string) {
	if characterID == robotCharacterID {
		s.appendToRobotChat(text)
		return
	}
	want := s.findWantByIDOrName(characterChatWantName(characterID))
	if want == nil {
		return
	}
	msg := webhookMessage{
		Own:       true,
		Sender:    characterID,
		Text:      text,
		Timestamp: time.Now().Format(time.RFC3339),
	}
	if traceparent != "" {
		msg.Murmur = fmt.Sprintf("murmur-%d", time.Now().UnixNano())
		bornIn(msg.Murmur, traceparent)
	}
	storeWebhookMessage(want, msg, ccStateCfg)
}

// robotNoticeSubtype marks a line the robot said on the app's behalf — a hint,
// "saved", "✗ failed" — rather than an answer its agent gave.
const robotNoticeSubtype = "notice"

// appendToRobotChat puts what the robot said into its chat window, as one of
// its own lines.
//
// The robot's chat is two lists on its want: cc_messages, what was said to it —
// which its agent answers — and cc_responses, what it said. A hint the app
// gives in the robot's voice used to go to neither: it appeared in a bubble of
// its own over the robot's cursor, a different thing from everything else the
// robot says, and was gone from the conversation once the bubble faded. Written
// as a response it is in the chat with the rest of the robot's words, and it
// asks the agent nothing.
func (s *Server) appendToRobotChat(text string) {
	robot := s.findWantByIDOrName(robotCharacterID)
	if robot == nil {
		return
	}
	mywant.AddChatResponse(robot, map[string]any{
		"text":      text,
		"timestamp": time.Now().Format(time.RFC3339),
		"subtype":   robotNoticeSubtype,
	})
}
