package server

import (
	"log"

	mywant "mywant/engine/core"
)

// webhookMessage represents a parsed incoming webhook message from any platform.
type webhookMessage struct {
	// Own: said by the character whose chat this is (a person's own words, a
	// mind's answer) — not said to them. Only these are murmured as theirs
	// (character_chat's new_message timing: if cc_latest_message.own).
	Own       bool   `json:"own,omitempty"`
	Sender    string `json:"sender"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp"`
	ChannelID string `json:"channel_id"`
	// Context: what goes to the model with the words but is not part of what
	// was said — where the speaker stands on the board (contextForSpeaker).
	// Kept apart so a chat shows the words alone; the agent joins the two
	// when it asks (claudeCodeWatcherThink).
	Context string `json:"context,omitempty"`
	// Character: the character who said it, when known — the board's chat
	// says it, and a speech addressed to the robot is its speaker's. Whose
	// story the turn it opens is part of (story.go).
	Character string `json:"character,omitempty"`
}

// webhookStateConfig holds state key names for a specific webhook platform.
type webhookStateConfig struct {
	LatestMessageKey string
	MessagesKey      string
	MessageCountKey  string
	LogPrefix        string
}

// storeWebhookMessage appends a message to the want state using FIFO (max 20) and
// increments the message count. This logic is shared between Teams and Slack handlers.
func storeWebhookMessage(want *mywant.Want, msg webhookMessage, cfg webhookStateConfig) {
	msgMap := map[string]any{
		"sender":     msg.Sender,
		"text":       msg.Text,
		"timestamp":  msg.Timestamp,
		"channel_id": msg.ChannelID,
	}
	if msg.Context != "" {
		msgMap["context"] = msg.Context
	}
	if msg.Character != "" {
		msgMap["character"] = msg.Character
	}
	if msg.Own {
		msgMap["own"] = true
	}
	messageCount := mywant.GetState(want, cfg.MessageCountKey, 0)
	messageCount++
	update := map[string]any{
		cfg.LatestMessageKey: msgMap,
		cfg.MessageCountKey:  messageCount,
		"action_by_agent":    "webhook_handler",
	}
	if cfg.MessagesKey == ccStateCfg.MessagesKey {
		// A chat: kept in the one store of what is said; its view made from it.
		mywant.AddChatMessage(want, msgMap)
	} else {
		// Another kind of inbox (Slack, Teams): its own buffer (FIFO, last 20).
		messages := append(mywant.GetState(want, cfg.MessagesKey, []any{}), msgMap)
		if len(messages) > 20 {
			messages = messages[len(messages)-20:]
		}
		update[cfg.MessagesKey] = messages
	}
	mywant.StoreStateMulti(want, update)

	log.Printf("%s Received message: %s from %s", cfg.LogPrefix, msg.Text, msg.Sender)
}

// webhookTypes is the list of want type names whose instances should appear in the
// webhook endpoint listing. "teams_notify" and "slack_notify" are no longer built-in
// but are loaded from custom-types; they are still listed here so that the
// GET /api/v1/webhooks endpoint remains useful even before a want of each type exists.
// Additional types are detected dynamically: any want that has a non-empty "webhook_url"
// state is also included.
var webhookTypes = []string{"webhook_receiver", "claude_code_thread", "coding", "goal"}

// storeRawWebhookPayload stores a raw JSON payload into the FIFO buffer keyed by cfg.
// Unlike storeWebhookMessage it does not try to extract sender/text fields —
// platform-specific parsing is left to downstream agents or skills.
func storeRawWebhookPayload(want *mywant.Want, payload map[string]any, cfg webhookStateConfig) {
	messages := mywant.GetState(want, cfg.MessagesKey, []any{})
	messages = append(messages, payload)
	if len(messages) > 20 {
		messages = messages[len(messages)-20:]
	}
	messageCount := mywant.GetState(want, cfg.MessageCountKey, 0)
	messageCount++
	mywant.StoreStateMulti(want, map[string]any{
		cfg.LatestMessageKey: payload,
		cfg.MessagesKey:      messages,
		cfg.MessageCountKey:  messageCount,
		"action_by_agent":    "webhook_handler",
	})
	log.Printf("%s Stored payload (count: %d)", cfg.LogPrefix, messageCount)
}

// ccStateCfg holds state key names for Claude Code webhook messages.
var ccStateCfg = webhookStateConfig{
	LatestMessageKey: "cc_latest_message",
	MessagesKey:      "cc_messages",
	MessageCountKey:  "cc_message_count",
	LogPrefix:        "[CC-WEBHOOK]",
}
