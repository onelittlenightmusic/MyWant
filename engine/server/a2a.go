package server

// The board's A2A interface (v1.0, JSON-RPC): what an agent off the board
// asks of the wants or tells them, by the skills its Agent Card lists
// (agent_card.go) — and nothing else: a capability the want answers the
// outside by (spec.answer.outside), a want that hears from outside
// (spec.hear any-outside). The outside is one, a person or an agent alike.
//
//	POST /a2a   SendMessage | GetTask | CancelTask | ListTasks
//
// Which skill a message is for: its metadata's skillId (the card's id,
// "<want>#<capability>" or "<want>#hear"); else, by its words, the one skill
// they name (as look names a want: its name, what it or its type is called,
// what the capability says it answers). Several, or none: the agent is told
// the skills, to say which.
//
// An answer by data is the items (a DataPart, application/json) and each in
// words (a TextPart); one in words is the data it reads, as lines — no model
// words it here. What is told is a murmur from Outside to the want, heard as
// a share is; its reply, when it comes within a moment, is the answer. Tasks
// are kept in memory, the latest few hundred.

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	ws "github.com/onelittlenightmusic/want-spec"

	mywant "mywant/engine/core"
)

// JSON-RPC and A2A error codes.
const (
	rpcParseError            = -32700
	rpcInvalidRequest        = -32600
	rpcMethodNotFound        = -32601
	rpcInvalidParams         = -32602
	rpcInternalError         = -32603
	a2aTaskNotFound          = -32001
	a2aTaskNotCancelable     = -32002
	a2aUnsupportedOperation  = -32004
	a2aContentTypeNotSupport = -32005
	a2aVersionNotSupported   = -32009
)

// Task states.
const (
	taskWorking   = "TASK_STATE_WORKING"
	taskCompleted = "TASK_STATE_COMPLETED"
	taskFailed    = "TASK_STATE_FAILED"
	taskRejected  = "TASK_STATE_REJECTED"
)

// a2aReplyWait is how long SendMessage waits before it answers with the task
// as it stands (still working, or waiting on the person); a2aLongWait, how
// long the task goes on waiting after that — for a mind's answer, the
// person's.
var (
	a2aReplyWait = 8 * time.Second
	a2aLongWait  = 15 * time.Minute
)

// Task states besides the ends.
const taskInputRequired = "TASK_STATE_INPUT_REQUIRED"

const a2aKeepTasks = 300

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type a2aPart struct {
	Text      string         `json:"text,omitempty"`
	Data      any            `json:"data,omitempty"`
	URL       string         `json:"url,omitempty"`
	Raw       string         `json:"raw,omitempty"`
	Filename  string         `json:"filename,omitempty"`
	MediaType string         `json:"mediaType,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

type a2aMessage struct {
	MessageID string         `json:"messageId"`
	ContextID string         `json:"contextId,omitempty"`
	TaskID    string         `json:"taskId,omitempty"`
	Role      string         `json:"role"`
	Parts     []a2aPart      `json:"parts"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

type a2aArtifact struct {
	ArtifactID  string    `json:"artifactId"`
	Name        string    `json:"name,omitempty"`
	Description string    `json:"description,omitempty"`
	Parts       []a2aPart `json:"parts"`
}

type a2aTaskStatus struct {
	State     string      `json:"state"`
	Message   *a2aMessage `json:"message,omitempty"`
	Timestamp string      `json:"timestamp"`
}

type a2aTask struct {
	ID        string         `json:"id"`
	ContextID string         `json:"contextId,omitempty"`
	Status    a2aTaskStatus  `json:"status"`
	Artifacts []a2aArtifact  `json:"artifacts,omitempty"`
	History   []a2aMessage   `json:"history,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

var a2aTasks struct {
	sync.Mutex
	byID  map[string]*a2aTask
	order []string
}

func keepTask(t *a2aTask) {
	a2aTasks.Lock()
	defer a2aTasks.Unlock()
	if a2aTasks.byID == nil {
		a2aTasks.byID = map[string]*a2aTask{}
	}
	if _, had := a2aTasks.byID[t.ID]; !had {
		a2aTasks.order = append(a2aTasks.order, t.ID)
	}
	a2aTasks.byID[t.ID] = t
	for len(a2aTasks.order) > a2aKeepTasks {
		delete(a2aTasks.byID, a2aTasks.order[0])
		a2aTasks.order = a2aTasks.order[1:]
	}
}

func taskByID(id string) (*a2aTask, bool) {
	a2aTasks.Lock()
	defer a2aTasks.Unlock()
	t, ok := a2aTasks.byID[id]
	return t, ok
}

// POST /a2a
func (s *Server) handleA2A(w http.ResponseWriter, r *http.Request) {
	reply := func(id any, result any, e *rpcError) {
		body := map[string]any{"jsonrpc": "2.0", "id": id}
		if e != nil {
			body["error"] = e
		} else {
			body["result"] = result
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
	// 1.x, and 0.3 (which may leave the header out), are spoken here.
	if v := strings.TrimSpace(r.Header.Get("A2A-Version")); v != "" && !strings.HasPrefix(v, "1.") && v != "1" && v != "0.3" {
		reply(nil, nil, &rpcError{Code: a2aVersionNotSupported, Message: "A2A version " + v + " is not supported; this agent speaks 1.0"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		reply(nil, nil, &rpcError{Code: rpcParseError, Message: "Invalid JSON payload"})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		reply(req.ID, nil, &rpcError{Code: rpcInvalidRequest, Message: "Request payload validation error"})
		return
	}
	var (
		result any
		e      *rpcError
	)
	switch req.Method {
	case "SendMessage", "message/send":
		result, e = s.a2aSendMessage(r, req.Params)
	case "GetTask", "tasks/get":
		result, e = a2aGetTask(req.Params)
	case "CancelTask", "tasks/cancel":
		result, e = a2aCancelTask(req.Params)
	case "ListTasks", "tasks/list":
		result, e = a2aListTasks(req.Params)
	case "SendStreamingMessage", "SubscribeToTask", "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig",
		"ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig", "GetExtendedAgentCard":
		e = &rpcError{Code: a2aUnsupportedOperation, Message: req.Method + " is not supported by this agent"}
	default:
		e = &rpcError{Code: rpcMethodNotFound, Message: "Method not found"}
	}
	reply(req.ID, result, e)
}

// a2aSkill is a skill on the card, resolved: the want and what of it.
type a2aSkill struct {
	card agentSkill
	want *mywant.Want
	cap  *mywant.WantCapabilityDef // nil: a hear skill
}

// outsideSkills are the card's skills, each with its want.
func (s *Server) outsideSkills() []a2aSkill {
	var out []a2aSkill
	for _, w := range s.boardWants() {
		for _, sk := range s.wantSkills(w) {
			x := a2aSkill{card: sk, want: w}
			if name := strings.TrimPrefix(sk.ID, w.Metadata.Name+capSep); name != "hear" {
				def := w.WantTypeDefinition
				if def == nil {
					def = s.typeDefinition(w.Metadata.Type)
				}
				if def != nil {
					for i := range def.Capabilities {
						if def.Capabilities[i].Name == name {
							c := def.Capabilities[i]
							x.cap = &c
						}
					}
				}
				if x.cap == nil {
					continue
				}
			}
			out = append(out, x)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].card.ID < out[j].card.ID })
	return out
}

// pickSkill is the skill the message is for: named (skillId), else the one
// its words name.
func (s *Server) pickSkill(msg a2aMessage, meta map[string]any, words string) (*a2aSkill, []a2aSkill) {
	skills := s.outsideSkills()
	id := ""
	for _, m := range []map[string]any{msg.Metadata, meta} {
		if v, ok := m["skillId"].(string); ok && v != "" {
			id = v
		}
	}
	if id != "" {
		for i := range skills {
			if skills[i].card.ID == id {
				return &skills[i], skills
			}
		}
		return nil, skills
	}
	if len(skills) == 1 {
		return &skills[0], skills
	}
	words = strings.TrimSpace(words)
	if words == "" {
		return nil, skills
	}
	// As look names a want (its name, what it or its type is called), then
	// what the skill says it is about.
	looks := make([]robotLookCandidate, len(skills))
	for i, sk := range skills {
		looks[i] = robotLookCandidate{name: sk.want.Metadata.Name, typ: sk.want.Metadata.Type, labels: sk.want.GetLabels(), params: sk.want.Spec.Params}
	}
	hit := map[int]bool{}
	matches, _ := s.robotLookMatches(words, looks)
	for _, m := range matches {
		hit[m.i] = true
	}
	l := robotLooseName(words)
	for i, sk := range skills {
		for _, t := range []string{sk.card.Name, sk.card.Description} {
			if t = robotLooseName(t); t != "" && (strings.Contains(l, t) || strings.Contains(t, l)) {
				hit[i] = true
			}
		}
	}
	// A want named whose skills differ (one answers, one hears): the
	// question asks, so the answer.
	var picked []int
	for i := range skills {
		if hit[i] {
			picked = append(picked, i)
		}
	}
	if len(picked) > 1 {
		var answers []int
		for _, i := range picked {
			if skills[i].cap != nil {
				answers = append(answers, i)
			}
		}
		if len(answers) == 1 && (strings.Contains(words, "？") || strings.Contains(words, "?") || strings.HasSuffix(words, "は")) {
			picked = answers
		}
	}
	if len(picked) == 1 {
		return &skills[picked[0]], skills
	}
	return nil, skills
}

type sendMessageParams struct {
	Message       a2aMessage     `json:"message"`
	Configuration map[string]any `json:"configuration,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

func (s *Server) a2aSendMessage(r *http.Request, raw json.RawMessage) (any, *rpcError) {
	var p sendMessageParams
	if err := json.Unmarshal(raw, &p); err != nil || len(p.Message.Parts) == 0 {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "Invalid parameters: a message with parts is required"}
	}
	var words, link []string
	for _, part := range p.Message.Parts {
		switch {
		case part.Text != "":
			words = append(words, part.Text)
		case part.URL != "" && !strings.HasPrefix(part.MediaType, "image/"):
			link = append(link, part.URL)
		case part.Data != nil:
			if b, err := json.Marshal(part.Data); err == nil {
				words = append(words, string(b))
			}
		case part.Raw != "" || strings.HasPrefix(part.MediaType, "image/"):
			return nil, &rpcError{Code: a2aContentTypeNotSupport, Message: "Pictures are not taken here yet: send words or links"}
		}
	}
	text := strings.Join(words, "\n")
	ctxID := p.Message.ContextID
	if ctxID == "" {
		ctxID = uuid.NewString()
	}
	task := &a2aTask{ID: uuid.NewString(), ContextID: ctxID, History: []a2aMessage{p.Message}}
	if p.Message.TaskID != "" {
		if prev, ok := taskByID(p.Message.TaskID); ok {
			task.ID, task.History = prev.ID, append(prev.History, p.Message)
		}
	}
	who := "agent"
	if v, ok := p.Metadata["agent"].(string); ok && strings.TrimSpace(v) != "" {
		who = strings.TrimSpace(v)
	}

	sk, skills := s.pickSkill(p.Message, p.Metadata, text)
	if sk == nil {
		var ids []string
		for _, x := range skills {
			ids = append(ids, x.card.ID+"（"+x.card.Name+"）")
		}
		why := "Say which skill: put its id in the message's metadata as skillId."
		if len(ids) == 0 {
			why = "Nothing here is open to the outside."
		}
		finish(task, taskRejected, why+" Skills: "+strings.Join(ids, ", "), nil)
		return map[string]any{"task": snapshot(task)}, nil
	}
	task.Metadata = map[string]any{"skillId": sk.card.ID}
	log.Printf("[a2a] %s → %s: %q", who, sk.card.ID, firstLine(text+" "+strings.Join(link, " "), 100))

	if sk.cap == nil {
		wait := true
		if v, ok := p.Configuration["returnImmediately"].(bool); ok && v {
			wait = false
		}
		s.a2aTell(task, sk, who, text, link, wait)
	} else {
		s.a2aAnswer(task, sk, who, r)
	}
	return map[string]any{"task": snapshot(task)}, nil
}

// a2aAnswer answers by the skill's capability, as the outside asks it.
func (s *Server) a2aAnswer(task *a2aTask, sk *a2aSkill, who string, r *http.Request) {
	c := *sk.cap
	if !mywant.AnswersOn(sk.want, c.Name, mywant.AnswerOutside) {
		finish(task, taskRejected, "「"+sk.want.Metadata.Name+"」はこれに外部からは答えません", nil)
		return
	}
	var parts []a2aPart
	if c.Returns != nil {
		inq, err := mywant.InquireBy(sk.want, c.Name, mywant.AnswerOutside, who)
		if err != nil {
			finish(task, taskFailed, err.Error(), nil)
			return
		}
		lines := make([]string, len(inq.Items))
		for i, it := range inq.Items {
			lines[i] = itemSentence(it)
		}
		say := strings.Join(lines, "\n")
		if len(lines) == 0 {
			say = "なし"
		}
		parts = []a2aPart{
			{Data: map[string]any{"want": inq.WantName, "capability": inq.Capability, "status": inq.Status, "items": inq.Items}, MediaType: "application/json"},
			{Text: say, MediaType: "text/plain"},
		}
	} else {
		// In words: what it reads, as lines — the asker's model words it.
		var b strings.Builder
		for _, kind := range c.Reads {
			switch kind {
			case "answers":
				b.WriteString(capAnswersText(sk.want) + "\n")
			case "answer_photos":
				b.WriteString(s.capPhotosText(sk.want, map[string]string{}) + "\n")
			case "state":
				b.WriteString(s.robotLookFull(sk.want.Metadata.Name, sk.want.Metadata.Type) + "\n")
			}
		}
		if p := strings.TrimSpace(c.Prompt); p != "" {
			b.WriteString("How it reads: " + strings.Join(strings.Fields(p), " ") + "\n")
		}
		parts = []a2aPart{{Text: strings.TrimSpace(b.String()), MediaType: "text/plain"}}
	}
	finish(task, taskCompleted, "", []a2aArtifact{{ArtifactID: uuid.NewString(), Name: sk.card.Name, Parts: parts}})
}

// a2aTell hands what was said to the want, as a murmur from Outside — to a
// character's mouth, said to the character — and waits for its answer: the
// want's reply, the character's mind's, or, the want asking the person
// first, theirs (input required meanwhile). It answers SendMessage with the
// task as it stands after a2aReplyWait, and goes on waiting after that; the
// asker reads the end with GetTask.
func (s *Server) a2aTell(task *a2aTask, sk *a2aSkill, who, text string, links []string, wait bool) {
	msg := outsideMessage{Text: text, From: who}
	if len(links) > 0 {
		msg.URL = links[0]
		if msg.Text == "" {
			msg.Text = links[0]
		}
	}
	m := msg.murmur(sk.want.Metadata.ID)
	character := ""
	if sk.want.Metadata.Type == characterChatWantType {
		character = sk.want.GetStringParam("character_id", "")
		if character != "" {
			m.Spec.To = &ws.MurmurParty{Kind: ws.MurmurPartyCharacter, ID: character}
		}
	}
	since := time.Now()
	kept, code, why := s.sayFromOutside(m)
	if code != 0 {
		finish(task, taskFailed, why, nil)
		return
	}
	task.Metadata["murmurId"] = kept.Metadata.ID
	setState(task, taskWorking, "")
	done := make(chan struct{})
	w := &a2aWaiter{task: task, wantID: sk.want.Metadata.ID, wantName: sk.want.Metadata.Name, murmurID: kept.Metadata.ID,
		mouth: character != "", since: since, done: done}
	addWaiter(w)
	go s.watch(w)
	if !wait {
		return
	}
	select {
	case <-done:
	case <-time.After(a2aReplyWait):
	}
}

// a2aWaiter is a task waiting on a want's answer.
type a2aWaiter struct {
	task     *a2aTask
	wantID   string
	wantName string
	murmurID string
	mouth    bool // a character's: its mind answers in its chat
	since    time.Time
	done     chan struct{}
	once     sync.Once
}

var a2aWaiting struct {
	sync.Mutex
	list []*a2aWaiter
}

func addWaiter(w *a2aWaiter) {
	a2aWaiting.Lock()
	a2aWaiting.list = append(a2aWaiting.list, w)
	a2aWaiting.Unlock()
}

func dropWaiter(w *a2aWaiter) {
	a2aWaiting.Lock()
	for i, x := range a2aWaiting.list {
		if x == w {
			a2aWaiting.list = append(a2aWaiting.list[:i], a2aWaiting.list[i+1:]...)
			break
		}
	}
	a2aWaiting.Unlock()
	w.once.Do(func() { close(w.done) })
}

func waitersOn(wantID string) []*a2aWaiter {
	a2aWaiting.Lock()
	defer a2aWaiting.Unlock()
	var out []*a2aWaiter
	for _, w := range a2aWaiting.list {
		if w.wantID == wantID {
			out = append(out, w)
		}
	}
	return out
}

// watch waits for the answer: the reply murmur, or a mind's in the mouth's
// chat. The person's answer to what the want asked ends it from asks.go
// (a2aAskAnswered).
func (s *Server) watch(w *a2aWaiter) {
	deadline := time.Now().Add(a2aLongWait)
	for time.Now().Before(deadline) {
		select {
		case <-w.done:
			return
		default:
		}
		answer := ""
		if w.mouth {
			answer = s.mouthAnswerSince(w.wantID, w.since)
		} else {
			answer = waitReply(w.murmurID, 0)
		}
		if answer != "" {
			finish(w.task, taskCompleted, answer, nil)
			dropWaiter(w)
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	// No answer in time: told all the same.
	if state := taskState(w.task); state == taskWorking {
		finish(w.task, taskCompleted, "「"+w.wantName+"」に伝えました。", nil)
	}
	dropWaiter(w)
}

// mouthAnswerSince is what the mouth's mind said in its chat since then.
func (s *Server) mouthAnswerSince(mouthID string, since time.Time) string {
	mouth := s.findWantByIDInAll(mouthID)
	if mouth == nil {
		return ""
	}
	for _, r := range mywant.GetState[[]any](mouth, "cc_responses", nil) {
		e, _ := r.(map[string]any)
		text, _ := e["text"].(string)
		at, _ := e["timestamp"].(string)
		t, err := time.Parse(time.RFC3339, at)
		if err == nil && !t.Before(since.Truncate(time.Second)) && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

// a2aAsking: the want asks the person before it goes on (asks.go) — the
// tasks waiting on it wait on the person, the question theirs to see.
func a2aAsking(wantID, say string, v askView) {
	for _, w := range waitersOn(wantID) {
		var choices []string
		for _, c := range v.Choices {
			choices = append(choices, c.Label)
		}
		setState(w.task, taskInputRequired, say+"（本人に確認しています）")
		a2aTasks.Lock()
		if m := w.task.Status.Message; m != nil {
			m.Parts = append(m.Parts, a2aPart{
				Data: map[string]any{"question": v.Question, "choices": choices, "asked": "person"}, MediaType: "application/json"})
		}
		a2aTasks.Unlock()
	}
}

// a2aAskAnswered: the person answered what the want asked — what was done,
// the answer of the tasks that waited on it.
func a2aAskAnswered(wantID, done string) {
	for _, w := range waitersOn(wantID) {
		finish(w.task, taskCompleted, done, nil)
		dropWaiter(w)
	}
}

// waitReply is the want's reply to the murmur, if one comes in time (0:
// looked for once).
func waitReply(murmurID string, wait time.Duration) string {
	deadline := time.Now().Add(wait)
	for {
		murmursMu.Lock()
		loadMurmursLocked()
		found := ""
		for i := len(murmurs) - 1; i >= 0; i-- {
			if murmurs[i].Spec.ReplyTo == murmurID && strings.TrimSpace(murmurs[i].Spec.Text) != "" {
				found = murmurs[i].Spec.Text
				break
			}
		}
		murmursMu.Unlock()
		if found != "" || !time.Now().Before(deadline) {
			return found
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// finish sets the task's end, with what is said, and keeps it.
func finish(task *a2aTask, state, said string, artifacts []a2aArtifact) {
	a2aTasks.Lock()
	task.Artifacts = artifacts
	a2aTasks.Unlock()
	setState(task, state, said)
}

// setState sets where the task is, with what is said, and keeps it.
func setState(task *a2aTask, state, said string) {
	a2aTasks.Lock()
	task.Status = a2aTaskStatus{State: state, Timestamp: time.Now().UTC().Format(time.RFC3339)}
	if said != "" {
		m := a2aMessage{MessageID: uuid.NewString(), ContextID: task.ContextID, TaskID: task.ID, Role: "ROLE_AGENT", Parts: []a2aPart{{Text: said}}}
		task.Status.Message = &m
		task.History = append(task.History, m)
	}
	a2aTasks.Unlock()
	keepTask(task)
}

func taskState(task *a2aTask) string {
	a2aTasks.Lock()
	defer a2aTasks.Unlock()
	return task.Status.State
}

// snapshot is the task as it stands, to send.
func snapshot(task *a2aTask) a2aTask {
	a2aTasks.Lock()
	defer a2aTasks.Unlock()
	out := *task
	out.History = append([]a2aMessage(nil), task.History...)
	if task.Status.Message != nil {
		m := *task.Status.Message
		m.Parts = append([]a2aPart(nil), m.Parts...)
		out.Status.Message = &m
	}
	return out
}

func a2aGetTask(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		ID            string `json:"id"`
		HistoryLength *int   `json:"historyLength"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.ID == "" {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "Invalid parameters: id is required"}
	}
	t, ok := taskByID(p.ID)
	if !ok {
		return nil, &rpcError{Code: a2aTaskNotFound, Message: "Task not found: " + p.ID}
	}
	out := snapshot(t)
	if p.HistoryLength != nil && *p.HistoryLength >= 0 && len(out.History) > *p.HistoryLength {
		out.History = out.History[len(out.History)-*p.HistoryLength:]
	}
	return out, nil
}

func a2aCancelTask(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.ID == "" {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "Invalid parameters: id is required"}
	}
	t, ok := taskByID(p.ID)
	if !ok {
		return nil, &rpcError{Code: a2aTaskNotFound, Message: "Task not found: " + p.ID}
	}
	// Waiting (on a want, a mind, the person): no longer waited for. What
	// was said was said; the want's answer, if it comes, is the board's.
	if st := taskState(t); st == taskWorking || st == taskInputRequired {
		var waiting *a2aWaiter
		a2aWaiting.Lock()
		for _, w := range a2aWaiting.list {
			if w.task == t {
				waiting = w
			}
		}
		a2aWaiting.Unlock()
		if waiting != nil {
			dropWaiter(waiting)
		}
		setState(t, "TASK_STATE_CANCELED", "")
		return snapshot(t), nil
	}
	return nil, &rpcError{Code: a2aTaskNotCancelable, Message: fmt.Sprintf("Task %s is already %s", t.ID, taskState(t))}
}

func a2aListTasks(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		ContextID string `json:"contextId"`
		Status    string `json:"status"`
		PageSize  int    `json:"pageSize"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.PageSize <= 0 || p.PageSize > 100 {
		p.PageSize = 50
	}
	a2aTasks.Lock()
	var tasks []a2aTask
	for i := len(a2aTasks.order) - 1; i >= 0 && len(tasks) < p.PageSize; i-- {
		t := a2aTasks.byID[a2aTasks.order[i]]
		if (p.ContextID == "" || t.ContextID == p.ContextID) && (p.Status == "" || t.Status.State == p.Status) {
			tasks = append(tasks, *t)
		}
	}
	total := len(a2aTasks.order)
	a2aTasks.Unlock()
	if tasks == nil {
		tasks = []a2aTask{}
	}
	return map[string]any{"tasks": tasks, "nextPageToken": "", "pageSize": p.PageSize, "totalSize": total}, nil
}
