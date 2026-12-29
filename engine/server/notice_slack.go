package server

// notice_slack.go — Slack, one more device: each slot one message, its words
// rewritten in place (chat.update) as the slot changes, as the app's
// notification is (notice_slots.go hands each change here).
//
// Set with `mywant config env set MYWANT_SLACK_BOT_TOKEN <xoxb-…>` and
// MYWANT_SLACK_CHANNEL (the channel's id); nothing is sent without both. The
// token is a secret: config env values under a token's name are emptied in a
// backup (core/backup.go). A slot changing several times within
// slackSettle is sent once, as it is then. A slot emptied (read) has its
// message marked read, and its next words are a new message — a notification
// again. Which message is a slot's (its ts) is kept in the slack_slots table.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

const slackSettle = 3 * time.Second

var slackAPI = "https://slack.com/api/"

type slackSlotRow struct {
	Channel string `json:"channel"`
	TS      string `json:"ts"`
	Read    bool   `json:"read,omitempty"`
}

var slackOut struct {
	sync.Mutex
	pending map[string]*wantNotice // slot → its words now (nil: emptied)
	traces  map[string]string      // slot → the trace it was last changed in
	timer   *time.Timer
	rows    map[string]slackSlotRow
	loaded  bool
}

func slackConfig() (token, channel string) {
	return os.Getenv("MYWANT_SLACK_BOT_TOKEN"), os.Getenv("MYWANT_SLACK_CHANNEL")
}

// slackSlot notes the slot's words now (nil: emptied), sent after slackSettle.
func slackSlot(slot string, n *wantNotice, traceparent string) {
	if t, c := slackConfig(); t == "" || c == "" {
		return
	}
	slackOut.Lock()
	defer slackOut.Unlock()
	if slackOut.pending == nil {
		slackOut.pending, slackOut.traces = map[string]*wantNotice{}, map[string]string{}
	}
	slackOut.pending[slot] = n
	slackOut.traces[slot] = traceparent
	if slackOut.timer == nil {
		slackOut.timer = time.AfterFunc(slackSettle, flushSlack)
	}
}

func slackTable() *mywant.KeptTable {
	t, err := mywant.Table("slack_slots")
	if err != nil {
		return nil
	}
	return t
}

func flushSlack() {
	slackOut.Lock()
	pending, traces := slackOut.pending, slackOut.traces
	slackOut.pending, slackOut.traces, slackOut.timer = nil, nil, nil
	if !slackOut.loaded {
		slackOut.rows, slackOut.loaded = map[string]slackSlotRow{}, true
		if t := slackTable(); t != nil {
			_ = t.Each(func(id string, data []byte) error {
				var r slackSlotRow
				if json.Unmarshal(data, &r) == nil {
					slackOut.rows[id] = r
				}
				return nil
			})
		}
	}
	rows := map[string]slackSlotRow{}
	for k, v := range slackOut.rows {
		rows[k] = v
	}
	slackOut.Unlock()

	token, channel := slackConfig()
	for slot, n := range pending {
		row, had := rows[slot]
		var err error
		_, sp := mywant.Span(mywant.ContextOf(traces[slot]), "notice.slack", mywant.Ref{Kind: mywant.ActorEngine, ID: "slack"}, mywant.Ref{Kind: "slot", ID: slot},
			attribute.String("slot", slot))
		switch {
		case n == nil && had && !row.Read:
			err = slackCall(token, "chat.update", map[string]any{"channel": row.Channel, "ts": row.TS,
				"text": "✓ 既読", "blocks": []any{}})
			row.Read = true
		case n == nil:
			sp.End()
			continue
		case had && !row.Read && row.Channel == channel:
			err = slackCall(token, "chat.update", map[string]any{"channel": row.Channel, "ts": row.TS, "text": slackText(n)})
		default:
			var ts string
			ts, err = slackPost(token, channel, slackText(n))
			row = slackSlotRow{Channel: channel, TS: ts}
		}
		mywant.EndSpan(sp, err)
		if err != nil {
			log.Printf("[slack] %s: %v", slot, err)
			continue
		}
		slackOut.Lock()
		slackOut.rows[slot] = row
		slackOut.Unlock()
		if t := slackTable(); t != nil {
			b, _ := json.Marshal(row)
			_ = t.Put(slot, b)
		}
	}
}

// slackText is the slot as one message: whose, then its words; a question's
// choices under it (answered in the app).
func slackText(n *wantNotice) string {
	var b strings.Builder
	if n.Avatar != "" {
		b.WriteString(n.Avatar + " ")
	}
	b.WriteString("*" + n.Title + "*\n")
	b.WriteString(n.Body)
	if len(n.Choices) > 0 {
		b.WriteString("\n→ " + strings.Join(n.Choices, " / "))
	}
	return b.String()
}

func slackPost(token, channel, text string) (string, error) {
	var out struct {
		TS string `json:"ts"`
	}
	if err := slackDo(token, "chat.postMessage", map[string]any{"channel": channel, "text": text}, &out); err != nil {
		return "", err
	}
	return out.TS, nil
}

func slackCall(token, method string, body map[string]any) error {
	return slackDo(token, method, body, nil)
}

func slackDo(token, method string, body map[string]any, into any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", slackAPI+method, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return err
	}
	var ok struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &ok)
	if !ok.OK {
		return fmt.Errorf("%s: %s", method, ok.Error)
	}
	if into != nil {
		return json.Unmarshal(raw, into)
	}
	return nil
}
