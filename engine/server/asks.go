package server

// The robot as the person's one counter: what wants ask of the person — what
// they cannot go on without (a hearer's proposals, which want a calendar asks,
// leave to reach Google) — is put to them by the robot, one set at a time,
// and the answers taken back to the want. A want's questions about one thing
// go together (a set); each may recommend its answer, and "お任せ" takes every
// recommendation at once. Nothing here times out: a question waits until it is
// answered or the want takes it back (WithdrawAsk), or the want is gone.
//
// Shown in the robot's bubble (its robot_offer) and its chat (the line's
// "ask"), the same structure for both, so one picker draws them: the question,
// its choices (which are recommended), whether several may be chosen, and the
// set's own replies (お任せ, ひとつずつ決める, あとはお任せ).

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	mywant "mywant/engine/core"
)

// askOfferPrefix marks the robot's offer as a want's question (askReply).
const askOfferPrefix = "ask-"

// The set's own replies.
const (
	askLeaveIt    = "お任せ"
	askOneByOne   = "ひとつずつ決める"
	askLeaveRest  = "あとはお任せ"
	askChooseDone = "決定"
)

// askSet is one want's questions about one thing.
type askSet struct {
	// ItemsOf, Items: the want whose answer items it asks about (what it
	// heard) and their keys — read once it is answered (told_items.go).
	ItemsOf string
	Items   []string
	// Said: the words last said in the chat for it — not said again as they
	// are (a restart puts it back on the screen only).
	Said      string
	ID        string
	WantID    string
	WantName  string
	Topic     string
	Proposals []mywant.Proposal
	// Chosen: each question's answer (labels), once answered; Left, those
	// answered by お任せ (the recommendation taken, not chosen).
	Chosen map[int][]string
	Left   map[int]bool
	// Learned: questions whose recommendation is the person's usual answer.
	Learned map[int]bool
	// Step: the question being asked (-1: the set as a whole, お任せ or one
	// by one). Picking: a multi question's choices taken so far.
	Step    int
	Picking []string
	At      time.Time
	// Restored: asked again on start (restoreAsks), the pages its choices
	// open not kept — a want asking the same gives them anew.
	Restored bool
	// Trace: the trace it was asked in (the murmur it heard); Links: the
	// murmur and its speaker, and the wants its answer changed or made.
	Trace string
	Links []rowLink
}

var personAsks struct {
	sync.Mutex
	queue []*askSet
}

// sameAsk: the same questions about the same thing (asked again by a want
// that runs every half hour, it is asked once).
func sameAsk(a *askSet, topic string, ps []mywant.Proposal) bool {
	if a.Topic != topic || len(a.Proposals) != len(ps) {
		return false
	}
	for i := range ps {
		x, y := a.Proposals[i], ps[i]
		if x.Ask != y.Ask || len(x.Options()) != len(y.Options()) {
			return false
		}
		for j, c := range x.Options() {
			if c.Label != y.Options()[j].Label {
				return false
			}
		}
	}
	return true
}

// askPerson queues the want's questions — in place of what it asked before —
// and shows them when nothing else is being asked.
func (s *Server) askPerson(w *mywant.Want, topic string, ps []mywant.Proposal) {
	s.askPersonHeard(w, topic, ps, nil)
}

// askPersonHeard is askPerson for what the want heard (its murmur: the
// question is in its trace, and joined to it and its speaker).
func (s *Server) askPersonHeard(w *mywant.Want, topic string, ps []mywant.Proposal, heard *mywant.HeardMurmur) {
	// What it is about and has been told them already — by the want, a
	// character, or seen — is not asked again (told_items.go).
	var items []string
	if heard != nil && heard.FromID != "" {
		var still []mywant.Proposal
		for _, p := range ps {
			if p.About != "" && noticeStore().eventRead(heard.FromID, p.About) {
				continue
			}
			if p.About != "" {
				items = append(items, p.About)
			}
			still = append(still, p)
		}
		if len(still) == 0 {
			return
		}
		ps = still
	}
	personAsks.Lock()
	var replaced *askSet
	for i, a := range personAsks.queue {
		if a.WantID != w.Metadata.ID {
			continue
		}
		if sameAsk(a, topic, ps) && !a.Restored {
			personAsks.Unlock()
			return
		}
		personAsks.queue = append(personAsks.queue[:i], personAsks.queue[i+1:]...)
		replaced = a
		break
	}
	set := &askSet{
		ID: fmt.Sprintf("%s%d", askOfferPrefix, time.Now().UnixNano()), WantID: w.Metadata.ID, WantName: w.Metadata.Name,
		Topic: topic, Chosen: map[int][]string{}, Left: map[int]bool{}, Learned: map[int]bool{}, Step: -1, At: time.Now(),
	}
	set.Trace, set.Links = askBorn(w, heard)
	if len(items) > 0 {
		set.ItemsOf, set.Items = heard.FromID, items
	}
	if replaced != nil && replaced.Restored && sameAsk(replaced, topic, ps) {
		// The same, asked again after a restart: its row goes on, the pages
		// its choices open given anew.
		set.ID, set.At, replaced = replaced.ID, replaced.At, nil
	}
	// What the person usually answers, recommended in place of the type's
	// own (asks_learn.go).
	set.Proposals = make([]mywant.Proposal, len(ps))
	for i, p := range ps {
		if usual, ok := usualAnswer(w.Metadata.Type, p); ok {
			p.Recommended = usual
			set.Learned[i] = true
		}
		set.Proposals[i] = p
	}
	if len(ps) == 1 {
		set.Step = 0
	}
	personAsks.queue = append(personAsks.queue, set)
	first := personAsks.queue[0] == set
	v, say := set.view()
	personAsks.Unlock()
	if replaced != nil {
		keepAsk(replaced, w.Metadata.Type, askReplaced, "")
	}
	keepAsk(set, w.Metadata.Type, askWaiting, "")
	// Asked from outside (A2A): what it waits on now is the person (a2a.go).
	a2aAsking(w.Metadata.ID, say, v)
	if first {
		s.presentAsk()
	}
}

// withdrawAsk takes back what the want asked.
func (s *Server) withdrawAsk(w *mywant.Want) {
	personAsks.Lock()
	shown := false
	var took *askSet
	for i, a := range personAsks.queue {
		if a.WantID == w.Metadata.ID {
			shown = i == 0
			took = a
			personAsks.queue = append(personAsks.queue[:i], personAsks.queue[i+1:]...)
			break
		}
	}
	personAsks.Unlock()
	if took != nil {
		keepAsk(took, w.Metadata.Type, askWithdrawn, "")
	}
	if shown {
		s.takeDownAsk()
		s.presentAsk()
	}
}

// currentAsk is the set being asked, its want still there (those whose want
// went are dropped).
func (s *Server) currentAsk() *askSet {
	personAsks.Lock()
	var gone []*askSet
	defer func() {
		personAsks.Unlock()
		for _, a := range gone {
			keepAsk(a, "", askGone, "")
		}
	}()
	for len(personAsks.queue) > 0 {
		a := personAsks.queue[0]
		if s.globalBuilder == nil || s.findWantByIDInAll(a.WantID) != nil {
			return a
		}
		gone = append(gone, a)
		personAsks.queue = personAsks.queue[1:]
	}
	return nil
}

// askView is what the picker draws.
type askView struct {
	ID       string        `json:"id"`
	Topic    string        `json:"topic,omitempty"`
	Want     string        `json:"want"`
	WantID   string        `json:"want_id,omitempty"`
	Question string        `json:"question"`
	Step     int           `json:"step"`  // 1-based; 0: the set as a whole
	Total    int           `json:"total"` // questions in the set
	Multi    bool          `json:"multi,omitempty"`
	Choices  []askViewPick `json:"choices"`
	Replies  []string      `json:"replies,omitempty"` // お任せ, ひとつずつ決める, あとはお任せ, 決定
	Picked   []string      `json:"picked,omitempty"`  // a multi question's choices taken so far
	Summary  []askViewDone `json:"summary,omitempty"` // the set as a whole: what お任せ would choose
}

type askViewPick struct {
	Label       string `json:"label"`
	Recommended bool   `json:"recommended,omitempty"`
	Open        string `json:"open,omitempty"` // a page opened on the screen it is chosen on
}

type askViewDone struct {
	Question string   `json:"question"`
	Choose   []string `json:"choose,omitempty"` // none: no recommendation, asked
}

func recommends(p mywant.Proposal, label string) bool {
	for _, r := range p.Recommended {
		if r == label {
			return true
		}
	}
	return false
}

// view is the set as it is to be asked now, and the words the robot says.
func (a *askSet) view() (askView, string) {
	// One id a question (a client puts away the one it answered, and the next
	// of the set is another), the set's id before it.
	v := askView{ID: fmt.Sprintf("%s.%d", a.ID, a.Step+1), Topic: a.Topic, Want: a.WantName, WantID: a.WantID, Total: len(a.Proposals)}
	anyRec := false
	for i, p := range a.Proposals {
		if _, done := a.Chosen[i]; !done && len(p.Recommended) > 0 {
			anyRec = true
		}
	}
	if a.Step < 0 {
		v.Question = fmt.Sprintf("%sについて、%dつ確認があります。", firstNonEmptyStr(a.Topic, "「"+a.WantName+"」"), len(a.Proposals))
		var rec []string
		for _, p := range a.Proposals {
			v.Summary = append(v.Summary, askViewDone{Question: p.Ask, Choose: p.Recommended})
			if len(p.Recommended) > 0 {
				rec = append(rec, strings.Join(p.Recommended, "・"))
			}
		}
		if anyRec {
			v.Replies = []string{askLeaveIt, askOneByOne}
		} else {
			v.Replies = []string{askOneByOne}
		}
		say := v.Question
		if len(rec) > 0 {
			say += "おすすめは「" + strings.Join(rec, "、") + "」です。"
		}
		return v, say
	}
	p := a.Proposals[a.Step]
	v.Step = a.Step + 1
	v.Question = p.Ask
	v.Multi = p.Multi
	v.Picked = a.Picking
	for _, c := range p.Options() {
		v.Choices = append(v.Choices, askViewPick{Label: c.Label, Recommended: recommends(p, c.Label), Open: c.Open})
	}
	if p.Multi {
		v.Replies = append(v.Replies, askChooseDone)
	}
	if len(a.Proposals) > 1 && anyRec {
		v.Replies = append(v.Replies, askLeaveRest)
	} else if len(p.Recommended) > 0 {
		v.Replies = append(v.Replies, askLeaveIt)
	}
	say := p.Ask
	if len(a.Proposals) > 1 {
		say = fmt.Sprintf("(%d/%d) %s", v.Step, v.Total, say)
	} else if a.Topic != "" {
		say = a.Topic + "：" + say
	}
	if len(p.Recommended) > 0 {
		usual := ""
		if a.Learned[a.Step] {
			usual = "・いつもの答え"
		}
		say += "（おすすめ：" + strings.Join(p.Recommended, "・") + usual + "）"
	}
	return v, say
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// replies are what can be said back: the choices, then the set's replies.
func (v askView) replies() []string {
	var out []string
	for _, c := range v.Choices {
		out = append(out, c.Label)
	}
	return append(out, v.Replies...)
}

// presentAsk shows the set being asked — in the bubble and the chat — if
// there is one.
func (s *Server) presentAsk() {
	a := s.currentAsk()
	if a == nil {
		return
	}
	personAsks.Lock()
	v, say := a.view()
	personAsks.Unlock()
	s.showAsk(v, say)
	personAsks.Lock()
	again := a.Said == noAddress(say)
	a.Said = noAddress(say)
	personAsks.Unlock()
	if !again {
		s.sayAsk(v, say)
	}
	askShown(a.ID)
}

// showAsk puts the question in the robot's bubble (its robot_offer).
func (s *Server) showAsk(v askView, say string) {
	robot, err := s.robotWantNow()
	if err != nil {
		return
	}
	// The robot's own offer gives way: one question at a time.
	robotOffers.Lock()
	robotOffers.pending = nil
	robotOffers.Unlock()
	robot.SetCurrent("robot_offer", map[string]any{
		"id": v.ID, "ask": say, "choices": v.replies(), "question": v, "at": time.Now().Format(time.RFC3339),
	})
}

// sayAsk says it in the chat, with the same question for its picker.
func (s *Server) sayAsk(v askView, say string) {
	robot, err := s.robotWantNow()
	if err != nil {
		return
	}
	entry := map[string]any{
		"text": say, "timestamp": time.Now().Format(time.RFC3339), "subtype": "fm",
		"choices": v.replies(), "question": v,
	}
	mywant.AddChatResponse(robot, entry)
	recordSpeechAs(theRobot.Character, say, "agent", speechAsk)
}

// takeDownAsk takes the question out of the bubble.
func (s *Server) takeDownAsk() {
	robot, err := s.robotWantNow()
	if err != nil {
		return
	}
	if o, ok := robot.GetCurrent("robot_offer"); ok {
		if m, ok := o.(map[string]any); ok {
			if id, _ := m["id"].(string); strings.HasPrefix(id, askOfferPrefix) {
				robot.SetCurrent("robot_offer", map[string]any{})
			}
		}
	}
}

var askLeaveWords = []string{"お任せ", "おまかせ", "任せ", "まかせ", "おすすめで", "おすすめにして"}

func saysLeaveIt(said string) bool {
	for _, w := range askLeaveWords {
		if strings.Contains(said, w) {
			return true
		}
	}
	return false
}

// pickedIn are the choices said names: every one for a multi question, the
// longest named for one; a yes or a no in words for はい / いいえ.
func pickedIn(p mywant.Proposal, said string) []string {
	l := robotLooseName(said)
	var got []string
	best := ""
	for _, c := range p.Options() {
		if cl := robotLooseName(c.Label); cl != "" && (l == cl || strings.Contains(l, cl)) {
			got = append(got, c.Label)
			if len([]rune(c.Label)) > len([]rune(best)) {
				best = c.Label
			}
		}
	}
	if len(got) == 0 && len(p.Choices) == 0 {
		switch offerReplyKind(said) {
		case "accept":
			return []string{mywant.ChoiceYes}
		case "skip":
			return []string{mywant.ChoiceNo}
		}
	}
	if !p.Multi && best != "" {
		return []string{best}
	}
	return got
}

// askReply takes said as the person's answer to the question being asked:
// the robot's reply, and the next question if any is still to be asked.
// false: said answers nothing asked.
func (s *Server) askReply(said string) (string, bool) {
	a := s.currentAsk()
	if a == nil {
		return "", false
	}
	said = strings.TrimSpace(said)
	personAsks.Lock()
	step, answered := a.Step, len(a.Chosen)
	reply, finished, ok := a.answer(said)
	moved := a.Step != step || len(a.Chosen) != answered
	personAsks.Unlock()
	if !ok {
		return "", false
	}
	if !finished {
		v, say := func() (askView, string) {
			personAsks.Lock()
			defer personAsks.Unlock()
			return a.view()
		}()
		s.showAsk(v, say)
		if !moved {
			// One more of several taken: the bubble shows it, nothing said.
			return reply, true
		}
		// The next question follows the reply in the chat.
		go func() {
			time.Sleep(300 * time.Millisecond)
			s.sayAsk(v, say)
		}()
		return reply, true
	}
	personAsks.Lock()
	for i, x := range personAsks.queue {
		if x == a {
			personAsks.queue = append(personAsks.queue[:i], personAsks.queue[i+1:]...)
			break
		}
	}
	personAsks.Unlock()
	s.takeDownAsk()
	done := s.carryOutAsk(a)
	keepAsk(a, s.wantTypeOf(a.WantID), askDone, done)
	// What was done, the answer of a task from outside that waited on it.
	a2aAskAnswered(a.WantID, done)
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.presentAsk()
	}()
	return done, true
}

// answer takes said into the set; finished when every question is answered.
func (a *askSet) answer(said string) (reply string, finished, ok bool) {
	leave := saysLeaveIt(said)
	if a.Step < 0 {
		switch {
		case leave:
			a.leaveRest(0)
		case strings.Contains(said, "ひとつずつ") || strings.Contains(said, "一つずつ") || strings.Contains(said, "決める"):
			a.Step = 0
			return "ひとつずつ聞きますね。", false, true
		default:
			return "", false, false
		}
	} else {
		p := a.Proposals[a.Step]
		switch {
		case p.Multi && strings.Contains(said, askChooseDone):
			// "A、B 決定" (a picker's choices sent at once), or 決定 alone
			// for those pressed one by one.
			got := pickedIn(p, strings.ReplaceAll(said, askChooseDone, ""))
			if len(got) == 0 {
				got = a.Picking
			}
			if len(got) == 0 {
				return "どれか選んでください。", false, true
			}
			a.Chosen[a.Step] = got
		case leave && len(a.Proposals) > 1 && a.Step < len(a.Proposals):
			// Said for this one too when it names nothing of its own.
			if got := pickedIn(p, said); len(got) > 0 {
				a.Chosen[a.Step] = got
			}
			a.leaveRest(a.Step)
		case leave:
			if len(p.Recommended) == 0 {
				return "これはおすすめがありません。選んでください。", false, true
			}
			a.Chosen[a.Step] = p.Recommended
			a.Left[a.Step] = true
		default:
			got := pickedIn(p, said)
			if len(got) == 0 {
				return "", false, false
			}
			if p.Multi && len(got) == 1 && !strings.ContainsAny(said, "、,と ") {
				// A button pressed: one more taken, until 決定.
				a.Picking = toggle(a.Picking, got[0])
				return "", false, true
			}
			a.Chosen[a.Step] = got
		}
		a.Picking = nil
	}
	// The next one not yet answered.
	for i := range a.Proposals {
		if _, done := a.Chosen[i]; !done {
			a.Step = i
			return "", false, true
		}
	}
	return "", true, true
}

// leaveRest takes the recommendation for every question from i not yet
// answered; one with none is left to be asked.
func (a *askSet) leaveRest(from int) {
	for i := from; i < len(a.Proposals); i++ {
		if _, done := a.Chosen[i]; done {
			continue
		}
		if r := a.Proposals[i].Recommended; len(r) > 0 {
			a.Chosen[i] = r
			a.Left[i] = true
		}
	}
}

func toggle(list []string, v string) []string {
	for i, x := range list {
		if x == v {
			return append(append([]string{}, list[:i]...), list[i+1:]...)
		}
	}
	return append(append([]string{}, list...), v)
}

// carryOutAsk does each answer's action, on the want that asked, and says
// what was done.
func (s *Server) carryOutAsk(a *askSet) string {
	w := s.findWantByIDInAll(a.WantID)
	if w == nil {
		return fmt.Sprintf("「%s」が見つかりません。", a.WantName)
	}
	var did, failed []string
	opened := false
	for i, p := range a.Proposals {
		for _, label := range a.Chosen[i] {
			for _, c := range p.Options() {
				if c.Label == label && c.Open != "" && c.Action == "" {
					opened = true // done on the page the screen opened
				}
				if c.Label != label || c.Action == "" {
					continue
				}
				if err := s.carryOut(w, c.Act(), &a.Links); err != nil {
					log.Printf("[ask] %s: %s → %s: %v", a.WantName, p.Ask, label, err)
					failed = append(failed, label)
				} else {
					did = append(did, label)
				}
			}
		}
	}
	if s.globalBuilder != nil {
		s.globalBuilder.TriggerSave()
	}
	switch {
	case len(failed) > 0:
		return fmt.Sprintf("「%s」でうまくいかないものがありました：%s", a.WantName, strings.Join(failed, "、"))
	case len(did) == 0 && opened:
		return "開いたページで済ませてください。済めば「" + a.WantName + "」が続けます。"
	case len(did) == 0:
		return "わかりました。何もしないでおきます。"
	}
	return fmt.Sprintf("「%s」：%s にしました。", a.WantName, strings.Join(did, "、"))
}

// pendingAsks says how many sets are waiting, for "確認することある？".
func pendingAsks() int {
	personAsks.Lock()
	defer personAsks.Unlock()
	return len(personAsks.queue)
}

var askAgainWords = []string{"確認することある", "確認事項", "聞きたいことある", "質問ある", "何か確認"}

// asksAgain: said asks what is waiting to be asked.
func asksAgain(said string) bool {
	for _, w := range askAgainWords {
		if strings.Contains(said, w) {
			return true
		}
	}
	return false
}
