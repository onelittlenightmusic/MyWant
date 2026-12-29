package types

// mind.go — a character's mind, whatever model answers for it.
//
// A mind is a capability labelled mind (its protocol the label's value),
// which a character's mouth (character_chat) requires when the character is
// made with it (CharacterMind). What every mind does is here, the same for
// all: the newest message said to the character handed to it once, one turn
// at a time; its answer said in the character's name (the chat, the bubble);
// nothing said when it answers MindQuiet; and a turn nobody asked for whose
// answer is given back to the caller (MindReply — an offer reads it,
// server/offer_model.go).
//
// What differs is one method, Turn: words in, words out. An ACP agent
// (Claude Code, and any other ACP agent: agent_mind_acp.go) keeps a session
// and may act on the board with tools; Apple FM (agent_mind_fm.go) only
// answers, from the conversation so far.

import (
	"context"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"strings"
	"sync"
	"time"

	. "mywant/engine/core"
)

// Mind answers for a character, one turn at a time.
type Mind interface {
	// Turn is one turn of character self's mind, in its mouth: its answer
	// (MindQuiet for nothing to say; "" when it failed — mindFail).
	Turn(mouth *Want, self string, turn MindTurn) string
}

// MindTurn is what a turn is given.
type MindTurn struct {
	// Text: the message (with who said it), or a question of the board's.
	Text string
	// Chat: a message said to the character — answered as a conversation;
	// else a question of the board's (an offer), answered as it says.
	Chat bool
}

// MindContext, when set (by the server), is what a turn is given beside the
// message: what person taught character self, and what it answered before,
// that fit what they said (server/want_context_taught.go,
// want_context_answers.go) — lines, "" for none. Chosen by rules; every mind
// gets them the same way, so it goes on whatever model answers.
var MindContext func(self, person, said string) string

// MindAnswered, when set (by the server), keeps every answer a mind gives —
// to a person, or to a question of the board's — in its character's
// history: the character's context, which outlives the model
// (server/want_context_answers.go). Every one, by rule: nothing is left out.
var MindAnswered func(mouth *Want, self string, a MindAnswer)

// MindAnswer is one turn as it is kept.
type MindAnswer struct {
	Mind   string // the mind that answered (its capability: mind_ollama…)
	From   string // who said it (a character's id; "" for the board)
	Said   string // what was said, or the board's question
	Answer string // what it answered (MindQuiet too)
	Chat   bool   // a conversation, or a question of the board's
}

// mindName is the mind character self was made with.
func mindName(self string) string {
	if c, ok := GetCharacter(self); ok && c.Mind != nil {
		return c.Mind.Agent
	}
	return ""
}

// mindEnder is a mind with something alive per mouth (an ACP session),
// ended when the mouth's run ends.
type mindEnder interface {
	EndWith(ctx context.Context, mouthID string)
}

// MindQuiet is the answer a mind gives when it has nothing to say: not said.
const MindQuiet = "なし"

// mindChannel marks what a mind said in its chat, so it is never handed back
// to it ("acp": what the first minds' answers were kept as).
const (
	mindChannel = "acp"
	mindSender  = "acp"
)

// Statuses its mouth's mind_status holds.
const (
	ws_idle     = "idle"
	ws_thinking = "thinking"
	ws_waiting  = "waiting"
	ws_failed   = "failed"
)

// mindState is what a mind reads and writes of its mouth.
var mindState = []StateAccessField{
	{Name: "cc_messages", Type: "array"},
	{Name: "cc_latest_message", Type: "object"},
	{Name: "cc_message_count", Type: "int"},
	{Name: "cc_activity", Type: "array"},
	{Name: "mind_status", Type: "string"},
	{Name: "mind_doing", Type: "string"},
	{Name: "mind_waiting", Type: "object"},
	{Name: "mind_decision", Type: "string"},
	{Name: "mind_answered", Type: "int"},
	{Name: "last_error", Type: "string"},
}

var (
	minds       sync.Map // capability name → Mind
	mindsMu     sync.Mutex
	mindRunning = map[string]bool{} // mouth id → in a turn
	mindSeen    sync.Map            // mouths this process has looked at
)

// RegisterMind makes m a mind characters can be made with: the capability
// name, labelled mind: protocol.
func RegisterMind(name, description, protocol string, m Mind) {
	minds.Store(name, m)
	RegisterMonitorAgentType(name, []Capability{{
		Name:        name,
		Gives:       []string{name},
		Description: description,
		StateAccess: mindState,
		Labels:      map[string]string{"mind": protocol},
	}}, func(ctx context.Context, want *Want) (bool, error) {
		if e, ok := m.(mindEnder); ok {
			e.EndWith(ctx, want.Metadata.ID)
		}
		mindStep(want, m)
		return false, nil
	})
}

// mindOf is character self's mind, if it has one registered.
func mindOf(self string) (Mind, bool) {
	c, ok := GetCharacter(self)
	if !ok || c.Mind == nil {
		return nil, false
	}
	m, ok := minds.Load(c.Mind.Agent)
	if !ok {
		return nil, false
	}
	return m.(Mind), true
}

// HasMind: character self has a mind registered here.
func HasMind(self string) bool {
	_, ok := mindOf(self)
	return ok
}

func mindBusy(mouthID string) bool {
	mindsMu.Lock()
	defer mindsMu.Unlock()
	return mindRunning[mouthID]
}

func mindSetBusy(mouthID string, on bool) {
	mindsMu.Lock()
	defer mindsMu.Unlock()
	if on {
		mindRunning[mouthID] = true
	} else {
		delete(mindRunning, mouthID)
	}
}

// mindStep hands the newest message said to the character to its mind,
// once — its answer comes back on its own, one turn at a time.
func mindStep(want *Want, m Mind) {
	if _, seen := mindSeen.LoadOrStore(want.Metadata.ID, true); !seen {
		if s := GetCurrent(want, "mind_status", ws_idle); s == ws_thinking || s == ws_waiting {
			StoreStateMulti(want, map[string]any{"mind_status": ws_idle, "mind_waiting": nil})
		}
	}
	count := GetCurrent(want, "cc_message_count", 0)
	done := GetCurrent(want, "mind_answered", 0)
	if count <= done || mindBusy(want.Metadata.ID) {
		return
	}
	want.SetCurrent("mind_answered", count)
	latest := GetCurrent(want, "cc_latest_message", map[string]any{})
	text, _ := latest["text"].(string)
	sender, _ := latest["sender"].(string)
	self := want.GetStringParam("character_id", "")
	channel, _ := latest["channel_id"].(string)
	// Its own words (its answer, said in its character's name) are never
	// handed back to it: answering itself, it talked on for ever.
	if strings.TrimSpace(text) == "" || channel == mindChannel || sender == mindSender || (self != "" && sender == self) {
		return
	}
	said := text
	if ctx, _ := latest["context"].(string); ctx != "" {
		text += "\n\n" + ctx
	}
	// Who said it, when a character did: the one to go back to and answer.
	if who, _ := latest["character"].(string); who != "" && who != self {
		name := who
		if c, ok := GetCharacter(who); ok && c.Name != "" {
			name = c.Name
		}
		text = fmt.Sprintf("%s（%s）から: %s", name, who, text)
		// What they taught it, and what it answered before, that fit.
		if MindContext != nil {
			if extra := MindContext(self, who, said); extra != "" {
				text += "\n\n" + extra
			}
		}
	}
	from, _ := latest["character"].(string)
	mindSetBusy(want.Metadata.ID, true)
	go func() {
		defer mindSetBusy(want.Metadata.ID, false)
		answer := mindTurn(want, m, self, MindTurn{Text: text, Chat: true})
		if answer != "" && MindAnswered != nil {
			MindAnswered(want, self, MindAnswer{Mind: mindName(self), From: from, Said: said, Answer: answer, Chat: true})
		}
		if answer != "" && answer != MindQuiet {
			mindSay(want, self, answer)
		}
	}()
}

// mindTurn runs one turn, its mouth's status kept: thinking, then idle —
// unless the turn failed (mindFail).
func mindTurn(want *Want, m Mind, self string, t MindTurn) string {
	StoreStateMulti(want, map[string]any{"mind_status": ws_thinking, "mind_doing": "", "last_error": ""})
	// A turn, a trace of its own linked to its mouth's: who answered, with
	// which mind, how long it took (words said only as text.*).
	_, sp := SpanLinked("mind.turn", Ref{Kind: ActorCharacter, ID: self}, Ref{Kind: ActorWant, ID: want.Metadata.ID},
		[]string{Traceparent(ContextFor(ActorWant, want.Metadata.ID))},
		attribute.String(AttrCharacter, self), attribute.Bool("mind.chat", t.Chat),
		attribute.String(TextAttrPrefix+"said", t.Text))
	answer := strings.TrimSpace(m.Turn(want, self, t))
	sp.SetAttributes(attribute.String("mind.status", GetCurrent(want, "mind_status", "")), attribute.String(TextAttrPrefix+"answer", answer))
	sp.End()
	if GetCurrent(want, "mind_status", "") != ws_failed {
		StoreStateMulti(want, map[string]any{"mind_status": ws_idle, "mind_doing": ""})
	}
	return answer
}

// MindReplyBy is MindReply by the mind named agent (a capability labelled
// mind), whatever self was made with — for one whose mouth is not a chat
// (the robot: its want is its mouth).
func MindReplyBy(agent string, mouth *Want, self, text string, wait time.Duration) (string, bool) {
	m, ok := minds.Load(agent)
	if !ok {
		return "", false
	}
	a, ok := mindReply(m.(Mind), mouth, self, text, wait)
	if ok && MindAnswered != nil {
		MindAnswered(mouth, self, MindAnswer{Mind: agent, Said: text, Answer: a})
	}
	return a, ok
}

// IsMind: agent is a mind registered here.
func IsMind(agent string) bool {
	_, ok := minds.Load(agent)
	return ok
}

func mindReply(m Mind, mouth *Want, self, text string, wait time.Duration) (string, bool) {
	if mouth == nil || mindBusy(mouth.Metadata.ID) {
		return "", false
	}
	mindSetBusy(mouth.Metadata.ID, true)
	got := make(chan string, 1)
	go func() {
		defer mindSetBusy(mouth.Metadata.ID, false)
		got <- mindTurn(mouth, m, self, MindTurn{Text: text})
	}()
	select {
	case a := <-got:
		return a, a != ""
	case <-time.After(wait):
		return "", false
	}
}

// mindSay puts a mind's answer in the chat in the character's name — and
// counts it answered, so it is not handed back to the mind.
func mindSay(want *Want, self, text string) {
	sender := self
	if sender == "" {
		sender = mindSender
	}
	msg := map[string]any{
		"sender":     sender,
		"text":       text,
		"timestamp":  time.Now().Format(time.RFC3339),
		"channel_id": mindChannel,
		"own":        true,
	}
	AddChatMessage(want, msg)
	// Said in the room as every character's words are: the bubble over their
	// head and the line in the column (the server's speech record).
	CharacterSpeaks(self, text, "agent")
	count := GetState(want, "cc_message_count", 0) + 1
	StoreStateMulti(want, map[string]any{
		"cc_latest_message": msg,
		"cc_message_count":  count,
		"mind_answered":     count,
	})
}

// mindFail: a turn that failed, kept on its mouth.
func mindFail(want *Want, err error) {
	want.StoreLog("[MIND] %v", err)
	StoreStateMulti(want, map[string]any{"mind_status": ws_failed, "mind_doing": "", "last_error": err.Error(), "mind_waiting": nil})
}
