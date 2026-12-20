package types

// agent_mind_plain.go — minds that only answer (mind.go): a model given the
// character, the conversation so far and the message, its words back. No
// tools: it cannot walk or change anything on the board (an ACP agent can,
// agent_mind_acp.go). One preamble and one reading of the conversation for
// all of them; each differs only in how it is asked.
//
//   - mind_apple_fm: Apple FM — this Mac's fmtool, or a device's model
//     (MindGenerate, set by the server).
//   - mind_ollama: a model an Ollama serves — the character's mind params
//     model (default plainOllamaModel) and host (default $OLLAMA_HOST, else
//     http://localhost:11434).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	. "mywant/engine/core"
)

func init() {
	RegisterWithInit(func() {
		RegisterMind("mind_apple_fm", "Apple FM (this Mac, or a device's): answers as the character in a few words — it cannot walk or change anything",
			"fm", plainMind{ask: askAppleFM})
		RegisterMind("mind_ollama", "A model an Ollama serves (params: model, host): answers as the character — it cannot walk or change anything",
			"ollama", plainMind{ask: askOllama})
	})
}

const (
	// plainHistory: how many lines of the conversation a turn is given.
	plainHistory = 8
	// plainWait: how long one answer may take.
	plainWait = 3 * time.Minute // a local model on a Mac (gemma4:12b) takes tens of seconds
	// plainOllamaModel: the model an Ollama mind asks when its params name none.
	plainOllamaModel = "gemma4:12b"
)

// MindGenerate is Apple FM asked a prompt — a device's model, else this
// Mac's (set by the server: generateText); unset, this Mac's fmtool.
var MindGenerate func(ctx context.Context, prompt string) (string, error)

// plainLine is one line of a turn: who says it, and its words.
type plainLine struct {
	Role string // system | user | assistant
	Text string
}

// plainMind is a mind that only answers, asked by ask.
type plainMind struct {
	ask func(ctx context.Context, self string, lines []plainLine) (string, error)
}

func (m plainMind) Turn(mouth *Want, self string, t MindTurn) string {
	lines := []plainLine{{Role: "system", Text: plainPreamble(self, t.Chat)}}
	if t.Chat {
		lines = append(lines, plainConversation(mouth, self)...)
	}
	lines = append(lines, plainLine{Role: "user", Text: t.Text})
	ctx, cancel := context.WithTimeout(context.Background(), plainWait)
	defer cancel()
	answer, err := m.ask(ctx, self, lines)
	if err != nil {
		mindFail(mouth, err)
		return ""
	}
	return plainClean(answer)
}

// plainPreamble: who the character is, and what it can and cannot do — in
// a conversation (chat) it only talks; a question of the board's (an offer)
// it answers as asked, what it offers done by the board on a yes.
func plainPreamble(self string, chat bool) string {
	name := self
	if c, ok := GetCharacter(self); ok && c.Name != "" {
		name = c.Name
	}
	if !chat {
		return fmt.Sprintf("あなたは MyWant の盤面にいるキャラクター「%s」です。"+
			"これは盤面からの問いです。書いてある「答え方」のとおりにだけ答えてください。"+
			"候補は、相手がはいと言えば盤面がするものです（案内も、調べ直しも）。", name)
	}
	return fmt.Sprintf("あなたは MyWant の盤面にいるキャラクター「%s」です。"+
		"話しかけた人に、やさしい話し言葉で短く（2文まで）答えてください。"+
		"あなたは盤面を歩いたり、want を変えたり、調べに行ったりはできません。知らないことは、知らないと言ってください。", name)
}

// plainConversation: the latest lines said in the mouth, oldest first — the
// character's own as the model's, the rest as the person's. The newest (the
// message itself) is the turn's text, so it is left out.
func plainConversation(mouth *Want, self string) []plainLine {
	var all []any
	if ChatLinesFunc != nil {
		all = ChatLinesFunc(mouth, ChatMessage, plainHistory+1)
	} else {
		all = GetState[[]any](mouth, "cc_messages", nil)
	}
	if len(all) > 0 {
		all = all[:len(all)-1]
	}
	if len(all) > plainHistory {
		all = all[len(all)-plainHistory:]
	}
	var out []plainLine
	for _, x := range all {
		m, _ := x.(map[string]any)
		text, _ := m["text"].(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		sender, _ := m["sender"].(string)
		channel, _ := m["channel_id"].(string)
		if sender == self || channel == mindChannel {
			out = append(out, plainLine{Role: "assistant", Text: text})
			continue
		}
		name := sender
		if who, _ := m["character"].(string); who != "" {
			name = who
			if c, ok := GetCharacter(who); ok && c.Name != "" {
				name = c.Name
			}
		}
		out = append(out, plainLine{Role: "user", Text: fmt.Sprintf("%s: %s", name, text)})
	}
	return out
}

var plainThinking = regexp.MustCompile(`(?s)<think>.*?</think>`)

// plainClean: the model's words without its thinking or quotes around them.
func plainClean(s string) string {
	s = plainThinking.ReplaceAllString(s, "")
	return strings.Trim(strings.TrimSpace(s), "「」\"")
}

// askAppleFM: the lines as one prompt (Apple FM takes one).
func askAppleFM(ctx context.Context, _ string, lines []plainLine) (string, error) {
	var b strings.Builder
	for _, l := range lines {
		switch l.Role {
		case "system":
			b.WriteString(l.Text + "\n\n")
		case "assistant":
			b.WriteString("あなた: " + l.Text + "\n")
		default:
			b.WriteString(l.Text + "\n")
		}
	}
	prompt := strings.TrimSpace(b.String())
	if MindGenerate != nil {
		return MindGenerate(ctx, prompt)
	}
	if text, ok := AskPlain(prompt, false); ok {
		return text, nil
	}
	return "", fmt.Errorf("apple fm did not answer")
}

// askOllama: the lines as an Ollama chat (POST /api/chat).
func askOllama(ctx context.Context, self string, lines []plainLine) (string, error) {
	model, host := plainOllamaModel, strings.TrimSpace(os.Getenv("OLLAMA_HOST"))
	if c, ok := GetCharacter(self); ok && c.Mind != nil {
		if v, ok := c.Mind.Params["model"].(string); ok && strings.TrimSpace(v) != "" {
			model = strings.TrimSpace(v)
		}
		if v, ok := c.Mind.Params["host"].(string); ok && strings.TrimSpace(v) != "" {
			host = strings.TrimSpace(v)
		}
	}
	if host == "" {
		host = "http://localhost:11434"
	}
	if !strings.Contains(host, "://") {
		host = "http://" + host
	}
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body := struct {
		Model    string `json:"model"`
		Messages []msg  `json:"messages"`
		Stream   bool   `json:"stream"`
	}{Model: model}
	for _, l := range lines {
		body.Messages = append(body.Messages, msg{Role: l.Role, Content: l.Text})
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(host, "/")+"/api/chat", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ollama: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("ollama: %w", err)
	}
	if out.Error != "" || resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama (%s): %s %s", model, resp.Status, out.Error)
	}
	return out.Message.Content, nil
}
