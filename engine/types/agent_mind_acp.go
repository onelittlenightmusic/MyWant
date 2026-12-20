package types

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	. "mywant/engine/core"
)

// The minds a character can have that are coding agents spoken to over the
// Agent Client Protocol: each an agent (a MonitorAgent) giving a capability
// labelled mind, which a character's mouth (character_chat) requires when
// the character was made with it (CharacterMind). Claude Code is one, through
// its ACP adapter; another ACP agent (Codex, Gemini CLI, goose) is one more
// registerAcpMind with its command.
//
// A message said to the character becomes a prompt of one ACP session, kept
// alive for the conversation, and what the agent says back is put in the
// character's chat in their name. The protocol is the SDK's
// (coder/acp-go-sdk); this only carries the words between it and the want.
func init() {
	RegisterWithInit(func() {
		registerAcpMind("mind_claude_code", "Claude Code (its ACP adapter): answers as the character, asking leave before it changes or runs anything",
			"npx -y @agentclientprotocol/claude-agent-acp")
	})
}

// acpMindState is what an ACP mind reads and writes of its mouth.
var acpMindState = []StateAccessField{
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

// registerAcpMind: a mind that is the ACP agent `command` starts — unless the
// character says another (its mind's params: command, cwd, mode).
func registerAcpMind(name, description, command string) {
	acpCommands.Store(name, command)
	RegisterMonitorAgentType(name, []Capability{{
		Name:        name,
		Gives:       []string{name},
		Description: description,
		StateAccess: acpMindState,
		Labels:      map[string]string{"mind": "acp"},
	}}, func(ctx context.Context, want *Want) (bool, error) {
		acpEndWith(ctx, want.Metadata.ID)
		acpMindStep(want, command)
		return false, nil
	})
}

// Statuses its mouth's mind_status holds.
const (
	ws_idle     = "idle"
	ws_thinking = "thinking"
	ws_waiting  = "waiting"
	ws_failed   = "failed"
)

// acpCommands: each ACP mind's default command, by its agent's name — for a
// turn not started by a message (MindNudge).
var acpCommands sync.Map

// MindBondContext, when set (by the server), is what a character's story
// with the wants gives it to offer the person it is answering (their bonds,
// server/robot_bond_offer.go), as lines to put after the message — "" for
// nothing. A rule's choice; the mind only says whether and how.
var MindBondContext func(self, person string) string

// MindQuiet is the answer a mind gives when it has nothing to say to a turn
// it was not asked (MindNudge): not put in its chat.
const MindQuiet = "なし"

// MindReply gives a character's mind a turn nobody asked for, on text, and
// gives back what it answered (MindQuiet too) — not said in its chat: the
// caller (an offer, server/offer_model.go) reads it. False when the mind is busy, has none
// that is an ACP agent, or does not answer within wait.
func MindReply(mouth *Want, self, text string, wait time.Duration) (string, bool) {
	c, ok := GetCharacter(self)
	if !ok || c.Mind == nil || mouth == nil {
		return "", false
	}
	def, ok := acpCommands.Load(c.Mind.Agent)
	if !ok || acpBusy(mouth.Metadata.ID) {
		return "", false
	}
	command, cwd, mode := acpMindParams(self, def.(string))
	acpSetBusy(mouth.Metadata.ID, true)
	got := make(chan string, 1)
	go func() {
		defer acpSetBusy(mouth.Metadata.ID, false)
		got <- acpTurnTo(mouth, command, cwd, mode, self, text, nil)
	}()
	select {
	case a := <-got:
		return a, a != ""
	case <-time.After(wait):
		return "", false
	}
}

// acpSeen: the mouths this process has looked at — a turn their state says is
// going on, from before a restart, is not going on any more.
var acpSeen sync.Map

// acpWatched: the agent run (its context) each mouth's session lives as long as.
var acpWatched sync.Map

// acpEndWith ends a mouth's agent when the agent run that started it ends —
// the mouth stopped or removed (its character deleted): no agent outlives it.
func acpEndWith(ctx context.Context, wantID string) {
	if prev, ok := acpWatched.Load(wantID); ok && prev == ctx {
		return
	}
	acpWatched.Store(wantID, ctx)
	go func() {
		<-ctx.Done()
		if cur, ok := acpWatched.Load(wantID); ok && cur == ctx {
			acpWatched.Delete(wantID)
			acpDrop(wantID)
		}
	}()
}

// acpMindStep hands the newest message said to the character to the agent,
// once — its answer comes back on its own (acpTurn), one turn at a time.
func acpMindStep(want *Want, defaultCommand string) {
	if _, seen := acpSeen.LoadOrStore(want.Metadata.ID, true); !seen {
		if s := GetCurrent(want, "mind_status", ws_idle); s == ws_thinking || s == ws_waiting {
			StoreStateMulti(want, map[string]any{"mind_status": ws_idle, "mind_waiting": nil})
		}
	}
	count := GetCurrent(want, "cc_message_count", 0)
	done := GetCurrent(want, "mind_answered", 0)
	if count <= done || acpBusy(want.Metadata.ID) {
		return
	}
	want.SetCurrent("mind_answered", count)
	latest := GetCurrent(want, "cc_latest_message", map[string]any{})
	text, _ := latest["text"].(string)
	sender, _ := latest["sender"].(string)
	self := want.GetStringParam("character_id", "")
	channel, _ := latest["channel_id"].(string)
	// Its own words (the agent's answer, said in its character's name) are
	// never handed back to it: answering itself, it talked on for ever.
	if strings.TrimSpace(text) == "" || channel == acpChannel || sender == acpSender || (self != "" && sender == self) {
		return
	}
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
		// What their story with the wants gives it to offer them.
		if MindBondContext != nil {
			if extra := MindBondContext(self, who); extra != "" {
				text += "\n\n" + extra
			}
		}
	}
	acpStart(want, defaultCommand, self, text)
}

// acpStart runs one turn of the character's mind on text, in the background,
// its answer said in the chat.
func acpStart(want *Want, defaultCommand, self, text string) {
	command, cwd, mode := acpMindParams(self, defaultCommand)
	acpSetBusy(want.Metadata.ID, true)
	go func() {
		defer acpSetBusy(want.Metadata.ID, false)
		acpTurn(want, command, cwd, mode, self, text)
	}()
}

// acpMindParams: the command, directory and mode the character's mind was
// made with, else the defaults.
func acpMindParams(self, defaultCommand string) (command, cwd, mode string) {
	var params map[string]any
	if c, ok := GetCharacter(self); ok && c.Mind != nil {
		params = c.Mind.Params
	}
	str := func(k, def string) string {
		if v, ok := params[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
		return def
	}
	home, _ := os.UserHomeDir()
	return str("command", defaultCommand), expandHome(str("cwd", home), home), str("mode", "default")
}

func expandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return home + p[1:]
	}
	return p
}

// ── the sessions, one a mind, kept alive between turns ──────────────────────

type acpSession struct {
	cmd     *exec.Cmd
	conn    *acp.ClientSideConnection
	id      acp.SessionId
	client  *acpClient
	command string
	cwd     string
	mode    string
	// told: whether it has been told who it is on the board (acpPreamble),
	// once a session, with the first thing said to it.
	told bool
}

var (
	acpMu       sync.Mutex
	acpSessions = map[string]*acpSession{}
	acpRunning  = map[string]bool{}
)

func acpBusy(wantID string) bool {
	acpMu.Lock()
	defer acpMu.Unlock()
	return acpRunning[wantID]
}

func acpSetBusy(wantID string, on bool) {
	acpMu.Lock()
	defer acpMu.Unlock()
	if on {
		acpRunning[wantID] = true
	} else {
		delete(acpRunning, wantID)
	}
}

// acpSessionFor is the mind's live session, started (the agent, its
// initialize, a new session in cwd) when there is none or it was started
// another way.
func acpSessionFor(want *Want, command, cwd, mode, self string) (*acpSession, error) {
	acpMu.Lock()
	s := acpSessions[want.Metadata.ID]
	acpMu.Unlock()
	if s != nil && s.command == command && s.cwd == cwd && s.mode == mode && s.cmd.ProcessState == nil {
		return s, nil
	}
	if s != nil {
		acpDrop(want.Metadata.ID)
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = cwd
	// Its own login: never this server's keys or a parent Claude Code's. And
	// who it is: MYWANT_CHARACTER, the character it answers for — so what it
	// runs as itself (mywant-guiex i …: walking, saying) is that character,
	// not whoever the CLI is set to be.
	cmd.Env = sanitizedSubprocessEnv()
	if self != "" {
		cmd.Env = append(cmd.Env, "MYWANT_CHARACTER="+self)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting %q: %w", command, err)
	}
	client := &acpClient{want: want}
	conn := acp.NewClientSideConnection(client, stdin, stdout)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := conn.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		// No files or terminal of ours: the agent works with its own.
		ClientCapabilities: acp.ClientCapabilities{},
	}); err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("initialize: %w", err)
	}
	sess, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("new session: %w", err)
	}
	// The session's mode (ACP session modes): the one the want asks for when
	// the agent has it — by default the one that asks before it acts, so what
	// it does to files or runs waits for a person's yes (mind_waiting).
	if asked := mode; asked != "" && sess.Modes != nil && string(sess.Modes.CurrentModeId) != asked {
		for _, m := range sess.Modes.AvailableModes {
			if string(m.Id) == asked {
				if _, err := conn.SetSessionMode(ctx, acp.SetSessionModeRequest{SessionId: sess.SessionId, ModeId: m.Id}); err != nil {
					_ = cmd.Process.Kill()
					return nil, fmt.Errorf("session mode %s: %w", asked, err)
				}
				break
			}
		}
	}
	s = &acpSession{cmd: cmd, conn: conn, id: sess.SessionId, client: client, command: command, cwd: cwd, mode: mode}
	go func() { _ = cmd.Wait() }()
	acpMu.Lock()
	acpSessions[want.Metadata.ID] = s
	acpMu.Unlock()
	want.StoreLog("[MIND] started %q in %s (session %s, mode %s)", command, cwd, sess.SessionId, mode)
	return s, nil
}

// ClearMindSession makes a character's mind forget the conversation: its
// session ended, the next message starting a new one (the chat's eraser,
// DELETE /wants/{id}/chat/session). Not while it is in a turn — the session
// is in use. Whether there was one to forget.
func ClearMindSession(wantID string) (bool, error) {
	if acpBusy(wantID) {
		return false, fmt.Errorf("the mind is in the middle of a turn; stop it first")
	}
	acpMu.Lock()
	_, had := acpSessions[wantID]
	acpMu.Unlock()
	acpDrop(wantID)
	return had, nil
}

func acpDrop(wantID string) {
	acpMu.Lock()
	s := acpSessions[wantID]
	delete(acpSessions, wantID)
	acpMu.Unlock()
	if s != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}

// acpTurn: one message to the agent and its answer back in the chat.
func acpTurn(want *Want, command, cwd, mode, self, text string) {
	acpTurnTo(want, command, cwd, mode, self, text, func(answer string) { acpSay(want, self, answer) })
}

// acpTurnTo: one turn, its answer handed to say (nil: only given back).
func acpTurnTo(want *Want, command, cwd, mode, self, text string, say func(string)) string {
	StoreStateMulti(want, map[string]any{"mind_status": ws_thinking, "mind_doing": "", "last_error": ""})
	s, err := acpSessionFor(want, command, cwd, mode, self)
	if err != nil {
		acpFail(want, err)
		return ""
	}
	if !s.told {
		s.told = true
		text = acpPreamble(self) + "\n\n" + text
	}
	s.client.begin()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if _, err := s.conn.Prompt(ctx, acp.PromptRequest{SessionId: s.id, Prompt: []acp.ContentBlock{acp.TextBlock(text)}}); err != nil {
		acpDrop(want.Metadata.ID)
		acpFail(want, fmt.Errorf("prompt: %w", err))
		return ""
	}
	answer := strings.TrimSpace(s.client.answer())
	// MindQuiet: nothing said — but given back as it is, read by the caller.
	if answer != "" && answer != MindQuiet && say != nil {
		say(answer)
	}
	StoreStateMulti(want, map[string]any{"mind_status": ws_idle, "mind_doing": ""})
	return answer
}

// acpPreamble tells a session who it is on the board and how it moves there:
// as its character, with the mywant-guiex skill's `i` commands — not with
// board_point, which walks the robot.
func acpPreamble(self string) string {
	name := self
	if c, ok := GetCharacter(self); ok && c.Name != "" {
		name = c.Name
	}
	return fmt.Sprintf("（前置き）あなたは MyWant の盤面にいるキャラクター「%s」（ID %s）として話しています。"+
		"盤面で自分が動いたり話したりするときは mywant-guiex スキルの i 系コマンドを使ってください"+
		"（i go <名前> で want や場所へ歩く、i say で話す、i change <want> key=value で want のパラメータを変える）。"+
		"何かを探しに行くときは i go <場所> --saying \"<場所>の天気を探している\" のように呟きながら歩くと、通りがかった関係する want が聞いて答えます。i go の出力には、途中で聞こえた want の言葉（<want> said: …）が出ます。"+
		"盤面のことを聞かれたら（「Nakanoの天気はどう？」など）、自分で調べに行ってください：i go <場所> --saying \"…\" で歩いて聞き、"+
		"分かったら聞いた人のところへ i go <その人の名前> で戻り、i say で答えを報告します（メッセージの頭の「<名前>（ID）から:」が聞いた人です）。"+
		"want を変えるときは必ず i change を使ってください。人の許可を待つことがあるので、タイムアウトは長め（10分）にしてください。"+
		"あなたは最初からこのキャラクターなので i am は不要です。"+
		"board_point はロボットを歩かせる道具なので、自分が行くのには使わないでください。"+
		"メッセージの後に「（絆から勧められること）」があれば、その人とあなたがこれまでにしてきたことから規則で選んだものです。"+
		"場面に合うときだけ、一言で勧めてかまいません（`mywant characters offers %[2]s --for <相手のID>` でも読めます）。"+
		"「あなたは…。…に勧めるか決めます。」で始まるメッセージは、人ではなく盤面からの問いです。書いてある「答え方」のとおりに答えるだけにして、何も実行しないでください（勧めた言葉は盤面が言い、はいなら盤面がします）。"+
		"返事は短く。", name, self)
}

func acpFail(want *Want, err error) {
	want.StoreLog("[MIND] %v", err)
	StoreStateMulti(want, map[string]any{"mind_status": ws_failed, "mind_doing": "", "last_error": err.Error(), "mind_waiting": nil})
}

// What the agent's own answers carry, so they are known as its own.
const (
	acpChannel = "acp"
	acpSender  = "acp"
)

// acpSay puts the agent's answer in the chat in the character's name — and
// counts it answered, so it is not handed back to the agent.
func acpSay(want *Want, self, text string) {
	sender := self
	if sender == "" {
		sender = acpSender
	}
	msg := map[string]any{
		"sender":     sender,
		"text":       text,
		"timestamp":  time.Now().Format(time.RFC3339),
		"channel_id": acpChannel,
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

// ── the client side the agent talks to ───────────────────────────────────────

// acpClient gathers what the agent says in a turn and stands for the person
// when it asks leave: its question in mind_waiting, the answer read back from
// mind_decision.
type acpClient struct {
	want *Want
	mu   sync.Mutex
	text strings.Builder
}

var _ acp.Client = (*acpClient)(nil)

func (c *acpClient) begin() {
	c.mu.Lock()
	c.text.Reset()
	c.mu.Unlock()
}

func (c *acpClient) answer() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String()
}

func (c *acpClient) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	u := n.Update
	switch {
	case u.AgentMessageChunk != nil:
		if t := u.AgentMessageChunk.Content.Text; t != nil {
			c.mu.Lock()
			c.text.WriteString(t.Text)
			c.mu.Unlock()
		}
	case u.ToolCall != nil:
		StoreStateMulti(c.want, map[string]any{"mind_doing": u.ToolCall.Title})
		RecordCCActivity(c.want, "tool", u.ToolCall.Title)
	case u.ToolCallUpdate != nil:
		if title, ok := u.ToolCallUpdate.Title.Value(); ok && title != "" {
			StoreStateMulti(c.want, map[string]any{"mind_doing": title})
		}
	}
	return nil
}

// acpWaitMax is how long a request for leave waits for a person.
const acpWaitMax = 15 * time.Minute

func (c *acpClient) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	cancelled := acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}
	title, _ := p.ToolCall.Title.Value()
	if title == "" {
		title = string(p.ToolCall.ToolCallId)
	}
	opts := make([]MindOption, 0, len(p.Options))
	for _, o := range p.Options {
		opts = append(opts, MindOption{ID: string(o.OptionId), Name: o.Name, Kind: string(o.Kind)})
	}
	chosen, ok := MindAsk(ctx, c.want, title, opts)
	if !ok {
		return cancelled, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: acp.PermissionOptionId(chosen)}}}, nil
}

// Files and a terminal are the agent's own: none offered (ClientCapabilities
// says so), and asked anyway, the method is not there.
func (c *acpClient) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound(acp.ClientMethodFsReadTextFile)
}
func (c *acpClient) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound(acp.ClientMethodFsWriteTextFile)
}
func (c *acpClient) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalCreate)
}
func (c *acpClient) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalKill)
}
func (c *acpClient) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalRelease)
}
func (c *acpClient) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalOutput)
}
func (c *acpClient) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalWaitForExit)
}
func (c *acpClient) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound(acp.ClientMethodElicitationCreate)
}
func (c *acpClient) CompleteElicitation(context.Context, acp.CompleteElicitationNotification) error {
	return nil
}
