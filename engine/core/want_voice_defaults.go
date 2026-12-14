package mywant

import "strings"

// want_voice_defaults.go — what a want says when its type gives it nothing to
// say: about itself (its status, how much it has done) to the one standing on
// it, and about each thing that happens to it (an event). One place, so the
// board's words are written once and not in every type's voice script, nor in
// the board's own code.
//
// Kept by language. Japanese is written first and is what is said today
// (VoiceLangDefault); another language is another book, and a line missing
// from it is said from the Japanese. For its own news (output, heard) a
// type's voice script (<type>.voice.py) is asked first and may say it its own
// way; what happens to a want on the board (hear_*) is said in these words.

// VoiceLangDefault is the language the default lines are said in.
const VoiceLangDefault = "ja"

// What happened, for a script saying a want's news rather than what it says
// to the one standing on it.
const (
	VoiceEventOutput   = "output"   // a new answer; Result is it
	VoiceEventAchieved = "achieved" // it got where it was going
	VoiceEventHeard    = "heard"    // it heard another want's murmur; Heard is it

	// Who a hearing want hears (spec.hear: the nearest of a type, within
	// earshot) changed because something on the board moved. Vars: from (the
	// one it hears now, or heard), to (the one heard instead).
	VoiceEventHearGained = "hear_gained" // one came into earshot: from
	VoiceEventHearFar    = "hear_far"    // the one it heard is too far now: from
	VoiceEventHearTaken  = "hear_taken"  // another is nearer: from, the one lost; to, the new one
)

// voiceBook is one language's default words.
type voiceBook struct {
	// greeting: what a want says with nothing about itself to tell — where
	// it stands being nothing to speak of (reaching, achieved).
	greeting []string
	status   map[WantStatus][]string
	warning  string
	// events: by event kind; {name} is a var of the event.
	events map[string][]string
}

var voiceBooks = map[string]*voiceBook{
	"ja": {
		greeting: jaGreeting,
		status:   jaStatus,
		warning:  jaWarning,
		events: map[string][]string{
			VoiceEventHearGained: {"{from} が聞こえるようになった", "{from} の声が届くようになった"},
			VoiceEventHearFar:    {"{from} が遠くて聞こえなくなった", "{from} は遠すぎて聞こえない"},
			VoiceEventHearTaken:  {"{to} のほうが近い、{from} は聞こえなくなった"},
		},
	},
}

// defaultBook is the book of the language said today.
func defaultBook() *voiceBook { return voiceBooks[VoiceLangDefault] }

// EventVoiceLines is what any want says of an event in lang (the default
// language's when lang has none), its vars filled in; nil when nothing is
// said of it by default.
func EventVoiceLines(lang, kind string, vars map[string]string) []string {
	book := voiceBooks[lang]
	if book == nil || book.events[kind] == nil {
		book = defaultBook()
	}
	lines := book.events[kind]
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		for k, v := range vars {
			l = strings.ReplaceAll(l, "{"+k+"}", v)
		}
		out[i] = l
	}
	return out
}

// The Japanese book.

// jaGreeting is all a want with no voice of its own says when where it
// stands is nothing to speak of: hello. It used to talk about how much it had
// done — 「はじめまして、やってみるね」, 「まだ3回だけ、覚えてる途中」,
// 「ベテランです」 — words with nothing in them, heard every time someone
// stepped on it.
var jaGreeting = []string{"こんにちは"}

// jaStatus is what a want says about where it stands, before anything about
// how much it has done: a want waiting for you or one that failed has that to
// say first. Quiet words, never a call — the board is somewhere to come back
// to, not something that shouts. A status not here (reaching, achieved) is
// greeted (jaGreeting); deleting says nothing.
var jaStatus = map[WantStatus][]string{
	WantStatusIdle:              {"準備してるよ", "これから始めるね"},
	WantStatusInitializing:      {"準備してるよ", "これから始めるね"},
	WantStatusPrepareAgent:      {"準備してるよ", "これから始めるね"},
	WantStatusWaitingUserAction: {"あなたの返事を待ってるよ", "急がなくていいよ"},
	WantStatusSuspended:         {"ひと休み中", "また呼んでね"},
	WantStatusFailed:            {"うまくいかなかった…", "もう一回やらせて"},
	WantStatusConfigError:       {"設定を見てもらえる？"},
	WantStatusModuleError:       {"調子が悪いみたい"},
	WantStatusCancelled:         {"別のに替わったよ"},
	WantStatusTerminated:        {"おしまい"},
	WantStatusArchived:          {"しまわれてます"},
}

// jaWarning is mixed into what a want says when it got where it is with
// something logged against it (reaching/achieved with a warning).
const jaWarning = "…ちょっと気になることがある"
