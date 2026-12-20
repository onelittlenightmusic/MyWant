package server

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	ws "github.com/onelittlenightmusic/want-spec"
	mywant "mywant/engine/core"
	"mywant/engine/types"
)

// A want changed by a character — PATCH /wants/{id}?as=<character>, which
// `mywant-guiex i change` sends. The change is theirs: in their story, and,
// when they are a mind that asks before it changes anything (the character's
// label ask-before-change, on unless "false"), made only once the person said
// yes in its mouth — the same ask, and the same buttons, as its agent's own
// requests for leave.

// storyKindWantChange: a character changed a want's parameters or labels.
const storyKindWantChange = "want.change"

// wantChangeAsk is what a change says when it is asked about: the want, and
// each value from what it was to what it would be.
func wantChangeAsk(who string, want *mywant.Want, params map[string]any, labels map[string]*string) string {
	old := want.GetSpec()
	var parts []string
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var was any
		if old != nil {
			was = old.Params[k]
		}
		if params[k] == nil {
			parts = append(parts, fmt.Sprintf("%s（%v）を消す", k, was))
		} else if was == nil {
			parts = append(parts, fmt.Sprintf("%s を %v にする", k, params[k]))
		} else {
			parts = append(parts, fmt.Sprintf("%s を %v から %v にする", k, was, params[k]))
		}
	}
	for k, v := range labels {
		if v == nil {
			parts = append(parts, "ラベル "+k+" を外す")
		} else {
			parts = append(parts, fmt.Sprintf("ラベル %s を %s にする", k, *v))
		}
	}
	return fmt.Sprintf("%s が「%s」を変えます: %s", who, want.Metadata.Name, strings.Join(parts, "、"))
}

// changeAllowed asks, when the character must, and says whether the change
// may be made. 0: yes; otherwise the status to refuse it with.
func (s *Server) changeAllowed(r *http.Request, as string, want *mywant.Want, params map[string]any, labels map[string]*string) (int, string) {
	c, ok := mywant.GetCharacter(as)
	if !ok {
		return http.StatusNotFound, "no character " + as
	}
	if !mywant.MindAsksBeforeChange(*c) {
		return 0, ""
	}
	mouth := s.findWantByIDOrName(characterChatWantName(as))
	if mouth == nil {
		return http.StatusConflict, c.Name + " has no mouth to ask with"
	}
	who := c.Name
	if who == "" {
		who = as
	}
	title := wantChangeAsk(who, want, params, labels)
	chosen, ok := types.MindAsk(r.Context(), mouth, title, []types.MindOption{
		{ID: "allow", Name: "許可", Kind: "allow_once"},
		{ID: "reject", Name: "拒否", Kind: "reject_once"},
	})
	if !ok || chosen != "allow" {
		return http.StatusForbidden, "the person did not allow it: " + title
	}
	return 0, ""
}

// storyWantChange puts the change in the character's story.
func (s *Server) storyWantChange(as string, want *mywant.Want, params map[string]any, labels map[string]*string) {
	detail := map[string]string{}
	for k, v := range params {
		detail["param."+k] = fmt.Sprint(v)
	}
	for k, v := range labels {
		if v == nil {
			detail["label."+k] = ""
		} else {
			detail["label."+k] = *v
		}
	}
	story.add(ws.StoryEvent{Character: as, Kind: storyKindWantChange, To: storyWantPlace(want), Detail: detail})
	story.add(ws.StoryEvent{Character: as, Kind: storyKindCharacterTool, To: storyWantPlace(want),
		Detail: map[string]string{"capability": "change"}})
}

// storyWantChangeBy puts in the story of the person's own character
// (?by=, a screen saying who uses it) what they changed of a want: the
// parameters whose values differ, and its name if renamed. Unlike ?as=, the
// person is the one changing it: nothing is asked.
func (s *Server) storyWantChangeBy(r *http.Request, before *mywant.Want, params map[string]any, name string) {
	by := strings.TrimSpace(r.URL.Query().Get("by"))
	if by == "" || r.URL.Query().Get("as") != "" || before == nil {
		return
	}
	if _, ok := mywant.GetCharacter(by); !ok {
		return
	}
	old := before.GetSpec().Params
	detail := map[string]string{}
	for k, v := range params {
		if v == nil {
			continue
		}
		if was, ok := old[k]; ok && fmt.Sprint(was) == fmt.Sprint(v) {
			continue
		}
		detail["param."+k] = fmt.Sprint(v)
	}
	if name != "" && name != before.Metadata.Name {
		detail["name"] = name
	}
	if len(detail) == 0 {
		return
	}
	story.add(ws.StoryEvent{Character: by, Kind: storyKindWantChange, To: storyWantPlace(before), Detail: detail})
}
