package mywant

// A want's conversation, kept in one store: everything said to it and by it —
// what a person or a character says to it in its chat, its answers, its
// murmurs, what is asked of it (an inquiry) and what it answers — kept by the
// server as murmurs (server/chat_store.go), each from someone to someone, an
// answer naming what it answers. Every writer of a want's chat goes through
// here; nothing writes the chat's state itself.
//
// cc_messages and cc_responses — what the chat's readers (its agents, its
// timings, the pages) read — are made from the store after each line: the
// latest of each, oldest first. They are a view of the store, not a second
// record.

import "time"

// The two sides of a chat.
const (
	ChatMessage  = "message"  // said to the want (a person, a character)
	ChatResponse = "response" // said by the want (its answer)
)

// How many lines of each side the chat's view holds.
const (
	ChatMessagesKept  = 20
	ChatResponsesKept = 100
)

// ChatKeepFunc keeps a line of a want's chat in the store (the server);
// ChatLinesFunc is a side's latest lines from it, oldest first;
// ChatAmendLastFunc changes the want's latest response in place (false: none
// there); ChatResetFunc starts the want's chat afresh (what was said is kept,
// the view starts empty).
var (
	ChatKeepFunc      func(w *Want, side string, entry map[string]any)
	ChatLinesFunc     func(w *Want, side string, limit int) []any
	ChatAmendLastFunc func(w *Want, change func(entry map[string]any) bool) bool
	ChatResetFunc     func(w *Want)
)

// AddChatMessage keeps what was said to the want in its chat.
func AddChatMessage(w *Want, entry map[string]any) { addChat(w, ChatMessage, entry) }

// AddChatResponse keeps what the want said in its chat.
func AddChatResponse(w *Want, entry map[string]any) { addChat(w, ChatResponse, entry) }

func addChat(w *Want, side string, entry map[string]any) {
	if w == nil || entry == nil {
		return
	}
	if _, ok := entry["timestamp"]; !ok {
		entry["timestamp"] = time.Now().Format(time.RFC3339)
	}
	// Its place in the conversation, kept with it in the store.
	stampChatSeq([]any{entry})
	if ChatKeepFunc != nil {
		ChatKeepFunc(w, side, entry)
		RefreshChatView(w)
		return
	}
	// No store (a test, the CLI on its own): the view is the record.
	key, kept := chatKey(side)
	list := append(append([]any{}, GetState[[]any](w, key, nil)...), entry)
	if len(list) > kept {
		list = list[len(list)-kept:]
	}
	w.StoreState(key, list)
}

// AmendLastChatResponse changes the want's latest response in place (its
// cards, once known): false when change declines it or there is none.
func AmendLastChatResponse(w *Want, change func(entry map[string]any) bool) bool {
	if w == nil {
		return false
	}
	if ChatAmendLastFunc != nil {
		if !ChatAmendLastFunc(w, change) {
			return false
		}
		RefreshChatView(w)
		return true
	}
	list := GetState[[]any](w, "cc_responses", nil)
	if len(list) == 0 {
		return false
	}
	last, ok := list[len(list)-1].(map[string]any)
	if !ok {
		return false
	}
	entry := make(map[string]any, len(last))
	for k, v := range last {
		entry[k] = v
	}
	if !change(entry) {
		return false
	}
	list = append(append([]any{}, list[:len(list)-1]...), entry)
	w.StoreState("cc_responses", list)
	return true
}

// ResetChat starts the want's chat afresh: its view empty, what was said
// kept in the store.
func ResetChat(w *Want) {
	if w == nil {
		return
	}
	if ChatResetFunc != nil {
		ChatResetFunc(w)
		RefreshChatView(w)
		return
	}
	w.StoreState("cc_messages", []any{})
	w.StoreState("cc_responses", []any{})
}

// RefreshChatView makes the chat's view from the store.
func RefreshChatView(w *Want) {
	if w == nil || ChatLinesFunc == nil {
		return
	}
	w.StoreState("cc_messages", ChatLinesFunc(w, ChatMessage, ChatMessagesKept))
	w.StoreState("cc_responses", ChatLinesFunc(w, ChatResponse, ChatResponsesKept))
}

func chatKey(side string) (string, int) {
	if side == ChatMessage {
		return "cc_messages", ChatMessagesKept
	}
	return "cc_responses", ChatResponsesKept
}
