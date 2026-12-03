package server

// What a request leaves out, filled with where the person who asked goes.
//
// 「天気」 said in the evening is the weather at home — the character's home
// at this part of the day (character_home.go): the place they ask for most
// then, in the type's own words (weather's `at` takes nakano where transit's
// `to` takes 中野坂上). A place the request said is never changed; one it did
// not is filled only when the character has a home then and the type takes it.
//
// Only a parameter that is not required: a required one left out means the
// request was not this type's after all (「国分寺はどこ？」 read as a route
// has no `to`), and filling it with home would make a want nobody asked for.
// Nor the type's here-param, which is where the person is now.

import (
	"fmt"
	"strings"
	"time"

	mywant "mywant/engine/core"
)

// robotHomeParams fills with the asker's home what they did not say, and says
// what it filled, for the robot to tell; "" when nothing.
func (s *Server) robotHomeParams(typ string, params map[string]any, who string) string {
	return s.robotHomeParamsAt(typ, params, who, personNow())
}

// robotHomeParamsAt is robotHomeParams at a time of day: an ask tested as it
// was said (laya_asks_check.go).
func (s *Server) robotHomeParamsAt(typ string, params map[string]any, who string, at time.Time) string {
	who = strings.TrimSpace(who)
	if who == "" {
		return ""
	}
	def := s.typeDefinition(typ)
	if def == nil {
		return ""
	}
	home := s.characterHomeAt(who, []string{typ}, at)
	word, ok := home.Says[typ]
	if !ok || word.Param == "" || word.Value == "" || word.Param == def.Metadata.Labels[robotHereLabel] {
		return ""
	}
	if v, said := params[word.Param]; said && v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
		return ""
	}
	for _, p := range def.Parameters {
		if p.Name == word.Param && p.Required {
			return ""
		}
	}
	params[word.Param] = word.Value
	return fmt.Sprintf(" (%s=%s: where the person goes at this part of the day (%s), as none was said)", word.Param, word.Value, home.Part)
}

// turnAsker is the character that asked a turn: the one it says, else the
// device's, else the one who just said its words (story.go).
func (s *Server) turnAsker(id string) string {
	turnsMu.Lock()
	var found *robotTurn
	if robot, err := s.robotWantNow(); err == nil {
		for _, t := range robotLoadTurns(robot) {
			if t.ID == id {
				t := t
				found = &t
				break
			}
		}
	}
	turnsMu.Unlock()
	if found == nil {
		return ""
	}
	return story.characterOf(found.Character, found.DeviceID, found.Question, storyDeviceCharacter)
}

// askerOf is who asked what was said, with no turn: the character given, else
// the one who just said these words.
func askerOf(character, said string) string {
	if c := strings.TrimSpace(character); c != "" {
		return c
	}
	return story.characterOf("", "", said, storyDeviceCharacter)
}

// Home said in words: 「国分寺からうち」.
//
// A place the person did say, but as a word for home rather than a name —
// うち, 家, 自宅 — is not a station or a city anyone could search for: Yahoo
// took 「うち」 for somewhere past 佐賀 (2026-12-03). Read here by a fixed
// dictionary, not by a model: the words are few and do not change.
//
// Home is the thing named 自宅, said in the parameter's kind — itself when it
// is of that kind, else a member of that kind of a constellation holding it
// (自宅 and 中野坂上 held together: a route's `to` takes 中野坂上). With no
// 自宅 so held, the asker's home at this part of the day, when the type says
// it in a parameter of that kind. Neither: the want is not made, and the
// person is asked — never a guess.

// homeWords are what people call home, said where a place goes.
var homeWords = map[string]bool{
	"うち": true, "おうち": true, "お家": true, "家": true, "いえ": true,
	"自宅": true, "我が家": true, "わが家": true, "マイホーム": true, "home": true,
}

// homeThingName is the thing home is kept as.
const homeThingName = "自宅"

func isHomeWord(v string) bool {
	return homeWords[strings.ToLower(strings.TrimSpace(v))]
}

// robotHomeWordsAt puts the place home is in each place parameter said as a
// word for home, and says what it put, for the robot to tell; an error when
// home is not known in the parameter's kind.
func (s *Server) robotHomeWordsAt(typ string, params map[string]any, who string, at time.Time) (string, error) {
	def := s.typeDefinition(typ)
	if def == nil {
		return "", nil
	}
	filled := ""
	var groups []homeGroup
	groupsRead := false
	for _, pk := range placeParams(def) {
		v, _ := params[pk[0]].(string)
		if !isHomeWord(v) {
			continue
		}
		if !groupsRead {
			groups, groupsRead = s.homeGroups(), true
		}
		place := homeThingIn(pk[1], s.homeThingKeys(), groups)
		if place == "" {
			place = s.askerHomeIn(def, typ, pk[1], who, at)
		}
		if place == "" {
			return "", fmt.Errorf("%s=%s means the person's home, and where that is as a %s is not known (no %s held with one, and no home learned at this part of the day): ask the person where — nothing was made", pk[0], v, pk[1], homeThingName)
		}
		if place == v {
			continue
		}
		params[pk[0]] = place
		filled += fmt.Sprintf(" (%s=%s: %s is the person's home)", pk[0], place, v)
	}
	return filled, nil
}

// homeThingKeys are the catalogs a thing named 自宅 is kept in.
func (s *Server) homeThingKeys() map[string]bool {
	keys := map[string]bool{}
	for _, t := range s.thingFulls() {
		if t.Value == homeThingName {
			keys[subtypeToKey(t.Subtype)] = true
		}
	}
	return keys
}

// homeThingIn is 自宅 said as a thing of subtype: itself when it is one, else
// a member of that kind of a constellation holding it; "" for none.
func homeThingIn(subtype string, homeKeys map[string]bool, groups []homeGroup) string {
	key := subtypeToKey(subtype)
	if homeKeys[key] {
		return homeThingName
	}
	for _, g := range groups {
		holds := false
		for _, t := range g.things {
			if t[1] == homeThingName && homeKeys[t[0]] {
				holds = true
			}
		}
		if !holds {
			continue
		}
		for _, t := range g.things {
			if t[0] == key && t[1] != homeThingName {
				return t[1]
			}
		}
	}
	return ""
}

// askerHomeIn is the asker's home at this part of the day as the type says it,
// when it says it in a parameter of subtype; "" otherwise.
func (s *Server) askerHomeIn(def *mywant.WantTypeDefinition, typ, subtype, who string, at time.Time) string {
	if strings.TrimSpace(who) == "" {
		return ""
	}
	word, ok := s.characterHomeAt(who, []string{typ}, at).Says[typ]
	if !ok || word.Value == "" {
		return ""
	}
	for _, p := range def.Parameters {
		if p.Name == word.Param && p.SubType == subtype {
			return word.Value
		}
	}
	return ""
}
