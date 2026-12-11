package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	mywant "mywant/engine/core"
)

// The robot's conversation is one record: its want's chat — cc_messages, what
// was said to it (a question from the phone, from the GUI's chat), and
// cc_responses, what it said (an answer, an offer asked with はい / いいえ, news
// it brings unasked). The GUI's chat shows it from the want; the phone shows
// it from here, the same lines in the same order (seq) from the last クリア
// (cc_session_resets) on. The board's bubble says each of the robot's lines
// as it is written (sayTurnAnswer, robotSayNotice).

// robotChatLine is one line of the robot's conversation.
type robotChatLine struct {
	// Seq orders the conversation (core's chat_seq.go), and names the line.
	Seq int64 `json:"seq"`
	// Who said it: "person" (cc_messages) or "robot" (cc_responses).
	Who       string `json:"who"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp,omitempty"`
	// For the robot's: answer (fm), notice (the app's own word), success /
	// error (its agent's).
	Subtype string      `json:"subtype,omitempty"`
	Cards   []robotCard `json:"cards,omitempty"`
	Choices []string    `json:"choices,omitempty"`
	// The turn it asked or answered; "" for a line said unasked.
	Turn   string `json:"turn,omitempty"`
	Sender string `json:"sender,omitempty"`
	// A processing line (subtype "trace", cc_traces): what was done inside
	// and its values — Text says it in the same key=value form.
	Trace map[string]any `json:"trace,omitempty"`
}

type robotChatResponse struct {
	// Chat: the want has a chat at all (GET /api/v1/wants/{id}/chat) — a
	// client shows the thread for one, and the want's own card for another.
	Chat  bool            `json:"chat"`
	Lines []robotChatLine `json:"lines"`
	// The last クリア: the conversation shown starts after it.
	ResetAt string `json:"resetAt,omitempty"`
}

// robotChat is the robot's conversation, in order, after the last reset; only
// the lines after seq `after` when it is given.
func (s *Server) robotChat(after int64) (robotChatResponse, error) {
	robot, err := s.robotWantNow()
	if err != nil {
		return robotChatResponse{}, err
	}
	s.moveChat(robot)
	return wantChat(robot, after), nil
}

// The robot's chat changing, told on its own: `robot_chat` {"mark"} — sent
// when a line is added or the chat cleared, and to each client as it connects
// (so a client knows this server tells it). The robot's want changes far more
// often than its chat (where it stands, what it suggests — every second on a
// busy board), and a phone that asked again on each of those, or every three
// seconds, kept its radio awake for nothing.
var robotChatTold struct {
	sync.Mutex
	mark string
}

// robotChatMark names the chat as it is now: how many lines of each kind, the
// last one's seq, and the last クリア.
func robotChatMark(robot *mywant.Want) string {
	var b strings.Builder
	for _, key := range []string{"cc_messages", "cc_responses", "cc_traces", "cc_session_resets"} {
		lines := mywant.GetCurrent(robot, key, []any{})
		last := ""
		if n := len(lines); n > 0 {
			if m, ok := lines[n-1].(map[string]any); ok {
				last = fmt.Sprint(m["seq"], m["timestamp"])
			} else {
				last = fmt.Sprint(lines[n-1])
			}
		}
		fmt.Fprintf(&b, "%d:%s|", len(lines), last)
	}
	return b.String()
}

// currentRobotChatMark is the mark now, "" when there is no robot.
func (s *Server) currentRobotChatMark() string {
	robot, err := s.robotWantNow()
	if err != nil || robot == nil {
		return ""
	}
	return robotChatMark(robot)
}

// tellRobotChat sends robot_chat when the robot's want is among the changed
// and its chat is not as last told.
func (s *Server) tellRobotChat(wants map[string]bool, all bool) {
	robot, err := s.robotWantNow()
	if err != nil || robot == nil || (!all && !wants[robot.Metadata.ID]) {
		return
	}
	mark := robotChatMark(robot)
	robotChatTold.Lock()
	changed := mark != robotChatTold.mark
	robotChatTold.mark = mark
	robotChatTold.Unlock()
	if changed {
		broadcastSSE("robot_chat", map[string]string{"mark": mark})
	}
}

// isChatWant: a want with a chat — its type keeps what was said to it
// (cc_messages). The robot, a character's chat, a coding agent.
func isChatWant(w *mywant.Want) bool {
	ok := w.StateLabels.Has("cc_messages")
	return ok
}

// wantChat is a chat want's conversation, in order, after its last reset;
// only the lines after seq `after` when it is given.
func wantChat(robot *mywant.Want, after int64) robotChatResponse {
	out := robotChatResponse{Chat: true}
	resets := mywant.GetCurrent(robot, "cc_session_resets", []any{})
	var resetAt time.Time
	if len(resets) > 0 {
		out.ResetAt = fmt.Sprint(resets[len(resets)-1])
		resetAt, _ = time.Parse(time.RFC3339, out.ResetAt)
	}
	read := func(key, who string) {
		raw, _ := json.Marshal(mywant.GetCurrent(robot, key, []any{}))
		var lines []robotChatLine
		_ = json.Unmarshal(raw, &lines)
		for _, l := range lines {
			if l.Text == "" {
				continue
			}
			l.Who = who
			at, perr := time.Parse(time.RFC3339, l.Timestamp)
			if l.Seq == 0 && perr == nil {
				l.Seq = at.Unix() * 1_000_000 // written before lines had seq
			}
			if !resetAt.IsZero() && perr == nil && at.Before(resetAt) {
				continue
			}
			if l.Seq <= after {
				continue
			}
			out.Lines = append(out.Lines, l)
		}
	}
	read("cc_messages", "person")
	read("cc_responses", "robot")
	// Its processing lines, where they fell between its words.
	n := len(out.Lines)
	read("cc_traces", "robot")
	for i := n; i < len(out.Lines); i++ {
		out.Lines[i].Subtype = traceSubtype
	}
	// Asked before answered, where two fall in the same place.
	sort.SliceStable(out.Lines, func(i, j int) bool {
		if out.Lines[i].Seq != out.Lines[j].Seq {
			return out.Lines[i].Seq < out.Lines[j].Seq
		}
		return out.Lines[i].Who == "person" && out.Lines[j].Who == "robot"
	})
	if out.Lines == nil {
		out.Lines = []robotChatLine{}
	}
	return out
}

// GET /api/v1/robot/chat[?after=<seq>]
func (s *Server) handleRobotChat(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	out, err := s.robotChat(after)
	if err != nil {
		httpError(w, err.Error(), http.StatusNotFound)
		return
	}
	s.JSONResponse(w, http.StatusOK, out)
}

// GET /api/v1/wants/{id}/chat[?after=<seq>] — any chat want's conversation,
// as the robot's (the phone draws a chat want's card as the thread itself);
// {"chat": false} for a want with none.
func (s *Server) handleWantChat(w http.ResponseWriter, r *http.Request) {
	want := s.findWantByIDOrName(mux.Vars(r)["id"])
	if want == nil {
		httpError(w, "want not found", http.StatusNotFound)
		return
	}
	if !isChatWant(want) {
		s.JSONResponse(w, http.StatusOK, robotChatResponse{Lines: []robotChatLine{}})
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	s.moveChat(want)
	s.JSONResponse(w, http.StatusOK, wantChat(want, after))
}

// traceSubtype marks a processing line: drawn as what was done, not as words.
const traceSubtype = "trace"

// robotTracesMax: the processing lines kept (a Spotify turns one out a song).
const robotTracesMax = 100

// robotChatTrace puts a processing line in the robot's chat (cc_traces): what
// it did inside — a step's name and its values, key=value in the text.
func (s *Server) robotChatTrace(step string, fields map[string]any, order []string) {
	robot, err := s.robotWantNow()
	if err != nil {
		return
	}
	text := step
	for _, k := range order {
		v, ok := fields[k]
		if !ok || v == nil || v == "" {
			continue
		}
		text += fmt.Sprintf(" %s=%v", k, v)
	}
	trace := map[string]any{"step": step}
	for k, v := range fields {
		if v != nil && v != "" {
			trace[k] = v
		}
	}
	traces := mywant.GetCurrent(robot, "cc_traces", []any{})
	traces = append(traces, map[string]any{
		"text": text, "timestamp": time.Now().Format(time.RFC3339), "subtype": traceSubtype, "trace": trace,
	})
	if len(traces) > robotTracesMax {
		traces = traces[len(traces)-robotTracesMax:]
	}
	robot.SetCurrent("cc_traces", traces)
}
