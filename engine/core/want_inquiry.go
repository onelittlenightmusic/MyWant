package mywant

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	want_spec "github.com/onelittlenightmusic/want-spec"
)

// A want asking another (an inquiry): the one asked answers by a capability
// its type declares with returns — the items in one of its state fields, each
// with its key and its labels (when, where, what it is called) — read as the
// want stands: no model, the want not run again, nothing changed. The one
// asking need not know the other's type: it finds who can answer by the words
// it was given ("ゴルフの予約") and the labels it needs (time), FindAnswerers.

// Labels an answered item is said by, besides MurmurLabelTime and
// MurmurLabelPlace — the same words whoever answers.
const (
	ItemLabelTitle = "title"
	ItemLabelURL   = "url"
	ItemLabelEnd   = "end" // RFC3339
)

// WantCapabilityReturns is what a capability answers as data (want-spec).
type WantCapabilityReturns = want_spec.CapabilityReturns

// Inquiry is one want's answer to an inquiry: who answered, how it stands,
// and the items.
type Inquiry struct {
	WantID     string       `json:"want_id"`
	WantName   string       `json:"want_name"`
	WantType   string       `json:"want_type"`
	Capability string       `json:"capability"`
	Status     WantStatus   `json:"status"`
	Items      []ChangeItem `json:"items"`
}

// Answerer is a want that can answer an inquiry: its capability, the labels
// its items are said by, and why it was found by the words asked.
type Answerer struct {
	WantID      string   `json:"want_id"`
	WantName    string   `json:"want_name"`
	WantType    string   `json:"want_type"`
	Capability  string   `json:"capability"`
	Description string   `json:"description"`
	Labels      []string `json:"labels"`
	Why         []string `json:"why,omitempty"`
}

// AnswerSpec is whom a want answers by its type's capabilities (want-spec):
// the wants on the board, and the outside too.
type AnswerSpec = want_spec.AnswerSpec

// Who asks a want by its capabilities.
const (
	AnswerWant    = "want"    // a want on the board (the robot is one)
	AnswerOutside = "outside" // from off the board — a person or another agent alike
	AnswerVisitor = "visitor" // whoever stays on it, offered it (want_suggest.go)
)

// AnswersOn says whether the want answers by its capability to who asks
// (AnswerWant, AnswerOutside, AnswerVisitor), as its spec.answer says —
// unset, the type's own: every capability to the wants and the visitor,
// none to the outside. One answered to
// the outside is answered to the wants as well.
func AnswersOn(w *Want, capability, audience string) bool {
	if w == nil {
		return false
	}
	var a *AnswerSpec
	if spec := w.GetSpec(); spec != nil {
		a = spec.Answer
	}
	in := func(list *[]string) bool {
		if list == nil {
			return false
		}
		for _, n := range *list {
			if n == capability {
				return true
			}
		}
		return false
	}
	if audience == AnswerVisitor {
		// Unset: every one its type says when to offer.
		return a == nil || a.Visitor == nil || in(a.Visitor)
	}
	outside := a != nil && in(a.Outside)
	if audience == AnswerOutside {
		return outside
	}
	if a == nil || a.Want == nil {
		return true
	}
	return in(a.Want) || outside
}

// BeforeInquireFunc brings what a want answers up to date before it is
// asked, for a want whose answer is not its own to keep (a character's
// mouth: who they are, from the character) — set by the server.
var BeforeInquireFunc func(w *Want)

// ErrNoReturns: the want has no capability of that name that answers as data.
type ErrNoReturns struct{ Want, Capability string }

func (e ErrNoReturns) Error() string {
	return fmt.Sprintf("%s has no capability %q that answers as data (returns)", e.Want, e.Capability)
}

// ReturnsCapabilities are the capabilities of the want's type that answer as
// data.
func ReturnsCapabilities(w *Want) []WantCapabilityDef {
	if w == nil || w.WantTypeDefinition == nil {
		return nil
	}
	var out []WantCapabilityDef
	for _, c := range w.WantTypeDefinition.Capabilities {
		if c.Returns != nil && strings.TrimSpace(c.Returns.From) != "" && strings.TrimSpace(c.Name) != "" {
			out = append(out, c)
		}
	}
	return out
}

// Inquire asks the want for its capability's items, as a want on the board
// asks. The capability is one its type declares with returns; empty names
// the only such one.
func Inquire(w *Want, capability string) (*Inquiry, error) {
	return InquireAs(w, capability, AnswerWant)
}

// InquireAs asks as who asks (AnswerWant, AnswerOutside): a capability the
// want does not answer them by is as none.
func InquireAs(w *Want, capability, audience string) (*Inquiry, error) {
	return InquireBy(w, capability, audience, "")
}

// InquiredFunc hears every inquiry answered — who asked (a want's name, the
// robot, an agent off the board; "" unknown), as whom, and the answer — for
// the want's conversation (the server keeps it as murmurs).
var InquiredFunc func(w *Want, asker, audience string, inq *Inquiry)

// InquireBy is InquireAs, by who asks: the answer kept with the want's
// conversation (InquiredFunc).
func InquireBy(w *Want, capability, audience, asker string) (*Inquiry, error) {
	inq, err := inquire(w, capability, audience)
	if err == nil && InquiredFunc != nil {
		InquiredFunc(w, asker, audience, inq)
	}
	return inq, err
}

func inquire(w *Want, capability, audience string) (*Inquiry, error) {
	if w != nil && BeforeInquireFunc != nil {
		BeforeInquireFunc(w)
	}
	if w == nil {
		return nil, fmt.Errorf("no want to ask")
	}
	var def *WantCapabilityDef
	var caps []WantCapabilityDef
	for _, c := range ReturnsCapabilities(w) {
		if AnswersOn(w, c.Name, audience) {
			caps = append(caps, c)
		}
	}
	for i := range caps {
		if caps[i].Name == capability || (capability == "" && len(caps) == 1) {
			def = &caps[i]
			break
		}
	}
	if def == nil {
		return nil, ErrNoReturns{Want: w.Metadata.Name, Capability: capability}
	}
	return &Inquiry{
		WantID:     w.Metadata.ID,
		WantName:   w.Metadata.Name,
		WantType:   w.Metadata.Type,
		Capability: def.Name,
		Status:     w.GetStatus(),
		Items:      ReturnedItems(*def.Returns, GetState[any](w, def.Returns.From, nil)),
	}, nil
}

// ReturnedItems are the items in v (a list, or one item; nothing for an empty
// one), each with its key and labels as returns says.
func ReturnedItems(r WantCapabilityReturns, v any) []ChangeItem {
	var list []any
	switch x := plainJSON(v).(type) {
	case nil:
	case []any:
		list = x
	case map[string]any:
		if len(x) > 0 {
			list = []any{x}
		}
	default:
		list = []any{x}
	}
	items := make([]ChangeItem, 0, len(list))
	for _, it := range list {
		key := ""
		if m, ok := it.(map[string]any); ok && r.Key != "" {
			key = strings.TrimSpace(fieldText(m[r.Key]))
		}
		if key == "" {
			key = ItemKey(it)
		}
		items = append(items, ChangeItem{Key: key, Value: it, Labels: returnedLabels(r, it)})
	}
	return items
}

// ReturnsLabels are the labels a capability's items are said by: those it
// names, else time and place (read off each item's own fields).
func ReturnsLabels(r WantCapabilityReturns) []string {
	if len(r.Labels) == 0 {
		return []string{MurmurLabelTime, MurmurLabelPlace}
	}
	out := make([]string, 0, len(r.Labels))
	for k := range r.Labels {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var labelFieldRe = regexp.MustCompile(`\{([A-Za-z0-9_.]+)\}`)

// returnedLabels: the item's own time and place, then each label returns
// names — a field, or words with {field} in them (an empty field left out of
// them; every one empty, the label left out).
func returnedLabels(r WantCapabilityReturns, it any) map[string]string {
	labels := itemLabels(it)
	if labels == nil {
		labels = map[string]string{}
	}
	m, _ := it.(map[string]any)
	for label, from := range r.Labels {
		var v string
		if strings.Contains(from, "{") {
			// A field empty is left out of the words; every one empty, the
			// label is ("ゴルフ" alone says nothing of the item).
			// A field already said inside another of them is not said
			// twice (a room "北新宿店/Room02" says its store).
			var vals []string
			for _, f := range labelFieldRe.FindAllStringSubmatch(from, -1) {
				vals = append(vals, fieldText(m[f[1]]))
			}
			said := func(got string) bool {
				for _, o := range vals {
					if o != got && strings.Contains(o, got) {
						return true
					}
				}
				return false
			}
			any := false
			v = labelFieldRe.ReplaceAllStringFunc(from, func(s string) string {
				got := fieldText(m[s[1:len(s)-1]])
				if got != "" && said(got) {
					return ""
				}
				any = any || got != ""
				return got
			})
			if any {
				v = strings.Join(strings.Fields(v), " ")
			} else {
				v = ""
			}
		} else {
			v = fieldText(m[from])
		}
		if v = strings.TrimSpace(v); v != "" {
			labels[label] = v
		} else {
			delete(labels, label)
		}
	}
	if len(labels) == 0 {
		return nil
	}
	return labels
}

func fieldText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64, int, int64, bool:
		return fmt.Sprint(x)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// plainJSON is v as JSON would read it back ([]any, map[string]any), so a
// list kept typed ([]map[string]any) is walked alike.
func plainJSON(v any) any {
	switch v.(type) {
	case nil, []any, map[string]any, string, float64, bool:
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	return out
}

// GivesLabels says whether a capability's items are said by every label in
// need.
func GivesLabels(r WantCapabilityReturns, need []string) bool {
	have := map[string]bool{}
	for _, l := range ReturnsLabels(r) {
		have[l] = true
	}
	for _, n := range need {
		if n = strings.TrimSpace(n); n != "" && !have[n] {
			return false
		}
	}
	return true
}

// FindAnswerersFunc finds the wants that can answer an inquiry put in words
// ("ゴルフの予約"), whose items are said by every label in need — set by the
// server, which knows the board's names (what a want and its type are
// called, its constellation). Empty words: every one that gives need.
var FindAnswerersFunc func(words string, need []string) ([]Answerer, error)

// FindAnswerers finds who can answer (FindAnswerersFunc).
func FindAnswerers(words string, need []string) ([]Answerer, error) {
	if FindAnswerersFunc == nil {
		return nil, fmt.Errorf("finding who can answer needs the server")
	}
	return FindAnswerersFunc(words, need)
}

// InquireNamed asks the want named (its name or id) — found on the board.
func InquireNamed(ref, capability string) (*Inquiry, error) {
	return InquireNamedBy(ref, capability, "")
}

// InquireNamedBy is InquireNamed, by who asks (a want's name).
func InquireNamedBy(ref, capability, asker string) (*Inquiry, error) {
	cb := GetGlobalChainBuilder()
	if cb == nil {
		return nil, fmt.Errorf("no board to ask on")
	}
	w, ok := cb.FindWantByName(ref)
	if !ok {
		if w, _, ok = cb.FindWantByID(ref); !ok {
			return nil, fmt.Errorf("no want %q", ref)
		}
	}
	return InquireBy(w, capability, AnswerWant, asker)
}
