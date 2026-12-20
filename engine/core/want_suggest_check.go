package mywant

import (
	"regexp"
	"sort"
	"strings"
)

// SuggestAnswerFields are the fields an answer has, for a capability's
// suggest, besides its type's state (the server's want_suggest.go fills
// them): the day it was found (M/D), and 今日 or that day.
var SuggestAnswerFields = map[string]bool{"answered_on": true, "answered_when": true}

var suggestFieldRef = regexp.MustCompile(`\{([A-Za-z0-9_.]+)\}`)

// SuggestFieldsMissing says, for each capability of def whose suggest names
// a field its answer will not have — not one of its state fields, nor
// SuggestAnswerFields — the capability and the field: a suggest that holds
// never, or words left unsaid, told when the type is loaded rather than
// found out on the board.
func SuggestFieldsMissing(def *WantTypeDefinition) []string {
	if def == nil {
		return nil
	}
	have := map[string]bool{}
	for _, st := range def.State {
		have[st.Name] = true
	}
	var out []string
	for _, c := range def.Capabilities {
		sg := c.Suggest
		if sg == nil {
			continue
		}
		names := []string{sg.If, sg.After, sg.Before}
		for _, text := range []string{sg.Fact, sg.Done} {
			for _, m := range suggestFieldRef.FindAllStringSubmatch(text, -1) {
				names = append(names, m[1])
			}
		}
		if sg.Open != nil {
			names = append(names, sg.Open.URL, sg.Open.GotoValues)
		}
		seen := map[string]bool{}
		for _, n := range names {
			n = strings.TrimSpace(n)
			if n == "" || seen[n] || have[n] || SuggestAnswerFields[n] {
				continue
			}
			seen[n] = true
			out = append(out, c.Name+": "+n)
		}
	}
	sort.Strings(out)
	return out
}
