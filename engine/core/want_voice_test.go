package mywant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// voiceWant is a want with n answers, the latest arriving at latest.
func voiceWant(t *testing.T, id string, n int, latest time.Time) *Want {
	t.Helper()
	w := NewWantWithLocals(Metadata{Name: "w-" + id, ID: id, Type: "voice_test"}, WantSpec{}, nil, "base")
	for i := 0; i < n; i++ {
		at := latest.Add(time.Duration(i-n+1) * time.Minute)
		w.AddResultHistory(ResultHistoryEntry{Result: fmt.Sprintf("answer-%d", i), Timestamp: at})
	}
	return w
}

// Where a want stands is said when it is something to tell — waiting, failed,
// put away; otherwise it says hello, whatever it has done (it used to talk
// about that: 「まだ3回だけ」); deleting it says nothing.
func TestDefaultVoiceFor(t *testing.T) {
	cases := []struct {
		status WantStatus
		want   []string // the lines, nil for none
	}{
		{WantStatusIdle, []string{"準備してるよ", "これから始めるね"}},
		{WantStatusWaitingUserAction, []string{"あなたの返事を待ってるよ", "急がなくていいよ"}},
		{WantStatusFailed, []string{"うまくいかなかった…", "もう一回やらせて"}},
		{WantStatusArchived, []string{"しまわれてます"}},
		{WantStatusReaching, []string{"こんにちは"}},
		{WantStatusAchieved, []string{"こんにちは"}},
		{WantStatusReachingWithWarning, []string{"こんにちは", defaultBook().warning}},
		{WantStatusAchievedWithWarning, []string{"こんにちは", defaultBook().warning}},
		{WantStatusDeleting, nil},
	}
	for _, c := range cases {
		if got := defaultVoiceFor(c.status, nil); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", c.status, got, c.want)
		}
	}
}

// A type's own words (its YAML voice:) are said in place of hello, and its line
// for where the want stands in place of the engine's; where it gives none the
// engine's still tells (failed, waiting for you).
func TestDefaultVoiceForType(t *testing.T) {
	typed := &TypeVoiceDef{
		Locale: "en",
		Lines:  []string{"I keep the time"},
		Status: map[string][]string{"waiting_user_action": {"Pick a date"}},
	}
	cases := []struct {
		status WantStatus
		want   []string
	}{
		{WantStatusReaching, []string{"I keep the time"}},
		{WantStatusAchieved, []string{"I keep the time"}},
		{WantStatusWaitingUserAction, []string{"Pick a date"}},
		{WantStatusFailed, []string{"うまくいかなかった…", "もう一回やらせて"}},
		{WantStatusReachingWithWarning, []string{"I keep the time", defaultBook().warning}},
		{WantStatusDeleting, nil},
	}
	for _, c := range cases {
		if got := defaultVoiceFor(c.status, typed); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", c.status, got, c.want)
		}
	}
}

// Without a script a want says hello, whatever it has done, and the same
// thing until it changes.
func TestWantVoiceDefault(t *testing.T) {
	base := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
	for _, n := range []int{0, 3, 20} {
		w := voiceWant(t, fmt.Sprintf("n%d", n), n, base)
		w.SetStatus(WantStatusReaching)
		if got := WantVoice(context.Background(), w, "").Say; got != "こんにちは" {
			t.Errorf("%d answers: %q", n, got)
		}
	}
}

// A script decides the line, gets the want handed to it, is run again only
// when the want changes, and a failing script is silence, not a crash.
func TestWantVoiceScript(t *testing.T) {
	saved := runVoiceScript
	defer func() { runVoiceScript = saved }()

	runs := 0
	var got map[string]any
	runVoiceScript = func(_ context.Context, script string, input []byte) (map[string]any, error) {
		runs++
		if err := json.Unmarshal(input, &got); err != nil {
			t.Fatalf("input is not JSON: %v", err)
		}
		if script == "broken.py" {
			return nil, errors.New("Traceback …")
		}
		state := got["state"].(map[string]any)
		if script == "moody.py" {
			return map[string]any{"say": "あと少し", "mood": "eager"}, nil
		}
		if script == "odd.py" {
			return map[string]any{"say": "うまくいかなかった", "mood": "furious"}, nil
		}
		return map[string]any{"say": fmt.Sprintf("あと%v個", state["left"])}, nil
	}

	w := voiceWant(t, "script", 2, time.Now())
	w.StoreState("left", 3)
	if say := WantVoice(context.Background(), w, "voice.py").Say; say != "あと3個" {
		t.Errorf("say = %q", say)
	}
	if got["name"] != "w-script" || got["type"] != "voice_test" || got["experience"] != float64(2) || got["last_answer"] != "answer-1" {
		t.Errorf("input = %v", got)
	}
	WantVoice(context.Background(), w, "voice.py")
	if runs != 1 {
		t.Errorf("unchanged want ran the script %d times", runs)
	}
	w.StoreState("left", 1)
	if say := WantVoice(context.Background(), w, "voice.py").Say; say != "あと1個" || runs != 2 {
		t.Errorf("after a change: %q (runs %d)", say, runs)
	}
	if say := WantVoice(context.Background(), voiceWant(t, "broken", 20, time.Now()), "broken.py").Say; say != "" {
		t.Errorf("a failing script says nothing, got %q", say)
	}
	if line := WantVoice(context.Background(), w, "voice.py"); line.Mood != MoodCalm {
		t.Errorf("a script that gives no mood is read by its words: %+v", line)
	}
	if line := WantVoice(context.Background(), voiceWant(t, "moody", 0, time.Now()), "moody.py"); line.Mood != MoodEager {
		t.Errorf("a script's own mood wins: %+v", line)
	}
	if line := WantVoice(context.Background(), voiceWant(t, "odd", 0, time.Now()), "odd.py"); line.Mood != MoodSad {
		t.Errorf("a mood the board cannot play is read from the words instead: %+v", line)
	}
}

// A line for a character is worked out with their bond (WantBondOf): handed
// to the script, and worked out again when what of it changes the words does.
func TestWantVoiceForBond(t *testing.T) {
	saved, savedBond := runVoiceScript, WantBondOf
	defer func() { runVoiceScript, WantBondOf = saved, savedBond }()
	stage := "new"
	WantBondOf = func(w *Want, character string) (map[string]any, string) {
		if character != "chr-a" {
			return nil, ""
		}
		return map[string]any{"character": character, "stage": stage}, stage
	}
	runs := 0
	runVoiceScript = func(_ context.Context, _ string, input []byte) (map[string]any, error) {
		runs++
		var got map[string]any
		_ = json.Unmarshal(input, &got)
		if b, ok := got["bond"].(map[string]any); ok {
			return map[string]any{"say": fmt.Sprintf("%vのあなた", b["stage"])}, nil
		}
		return map[string]any{"say": "こんにちは"}, nil
	}
	w := voiceWant(t, "bond", 1, time.Now())
	if say := WantVoiceFor(context.Background(), w, "voice.py", "chr-a").Say; say != "newのあなた" {
		t.Errorf("say = %q", say)
	}
	if say := WantVoice(context.Background(), w, "voice.py").Say; say != "こんにちは" {
		t.Errorf("to no one: %q", say)
	}
	WantVoiceFor(context.Background(), w, "voice.py", "chr-a")
	if runs != 2 {
		t.Errorf("an unchanged bond ran the script again (runs %d)", runs)
	}
	stage = "friend"
	if say := WantVoiceFor(context.Background(), w, "voice.py", "chr-a").Say; say != "friendのあなた" || runs != 3 {
		t.Errorf("after the stage rose: %q (runs %d)", say, runs)
	}
}

// News is said by the same script, told what happened; a type with no script,
// or a script with nothing to say to it, leaves the news to be said plainly.
func TestWantNewsVoice(t *testing.T) {
	saved := runVoiceScript
	defer func() { runVoiceScript = saved }()

	runs := 0
	runVoiceScript = func(_ context.Context, script string, input []byte) (map[string]any, error) {
		runs++
		var got map[string]any
		if err := json.Unmarshal(input, &got); err != nil {
			t.Fatalf("input is not JSON: %v", err)
		}
		ev, _ := got["event"].(map[string]any)
		if script == "quiet.py" || ev == nil {
			return map[string]any{"say": nil}, nil
		}
		switch ev["kind"] {
		case VoiceEventOutput:
			return map[string]any{"say": fmt.Sprintf("%vだったよ", ev["result"])}, nil
		case VoiceEventAchieved:
			return map[string]any{"say": "できた！", "mood": MoodJoy}, nil
		}
		return nil, nil
	}

	w := voiceWant(t, "news", 2, time.Now())
	if line := WantNewsVoice(context.Background(), w, "voice.py", VoiceEvent{Kind: VoiceEventOutput, Result: "晴れ"}); line.Say != "晴れだったよ" {
		t.Errorf("output: %+v", line)
	}
	if line := WantNewsVoice(context.Background(), w, "voice.py", VoiceEvent{Kind: VoiceEventAchieved}); line.Say != "できた！" || line.Mood != MoodJoy {
		t.Errorf("achieved: %+v", line)
	}
	WantNewsVoice(context.Background(), w, "voice.py", VoiceEvent{Kind: VoiceEventAchieved})
	if runs != 3 {
		t.Errorf("news is never cached: %d runs", runs)
	}
	if line := WantNewsVoice(context.Background(), w, "quiet.py", VoiceEvent{Kind: VoiceEventOutput, Result: "x"}); line.Say != "" {
		t.Errorf("a script with nothing to say: %+v", line)
	}
	before := runs
	if line := WantNewsVoice(context.Background(), w, "", VoiceEvent{Kind: VoiceEventOutput, Result: "x"}); line.Say != "" || runs != before {
		t.Errorf("no script: %+v (runs %d)", line, runs-before)
	}
	// Standing on the tile is told nothing happened.
	if say := WantVoice(context.Background(), voiceWant(t, "standing", 0, time.Now()), "voice.py").Say; say != "" {
		t.Errorf("standing carried an event: %q", say)
	}
}

// Every default line has the mood its words say, and the stronger feeling is
// heard first.
func TestMoodOf(t *testing.T) {
	cases := map[string]string{
		"できたよ":                MoodJoy,
		"いつもありがとう":            MoodJoy,
		"12回こなしたよ":            MoodJoy,
		"はじめての仕事だ":            MoodEager,
		"今日も任せて":              MoodEager,
		"まだ3回だけ、覚えてる途中":       MoodEager,
		"準備してるよ":              MoodCalm,
		"ひと休み中":               MoodCalm,
		"しまわれてます":             MoodCalm,
		"あなたの返事を待ってるよ":        MoodWaiting,
		"急がなくていいよ":            MoodWaiting,
		"うまくいかなかった…":          MoodSad,
		"おしまい":                MoodSad,
		"設定を見てもらえる？":          MoodWorried,
		"調子が悪いみたい":            MoodWorried,
		defaultBook().warning: MoodWorried,
		"雪だ！足元に気をつけて":         MoodWorried,
		"全部終わった！":             MoodJoy,
		"今日は空が見えなかった":         MoodSad,
		"霧で前が見えないよ":           MoodWorried,
	}
	for line, want := range cases {
		if got := moodOf(line); got != want {
			t.Errorf("%q: %s, want %s", line, got, want)
		}
	}
}

func TestVoiceLines(t *testing.T) {
	if l := voiceLines(nil); l != nil {
		t.Errorf("null: %v", l)
	}
	if l := voiceLines("  "); l != nil {
		t.Errorf("blank: %v", l)
	}
	if l := voiceLines([]any{"a", "", 3, "b"}); len(l) != 2 || l[0] != "a" || l[1] != "b" {
		t.Errorf("list: %v", l)
	}
}

func TestVoiceScriptDiscovery(t *testing.T) {
	// Found where it really is (realScriptPath): the temp dir itself may sit
	// behind a link (/var → /private/var on macOS).
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("print('{}')"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	yaml := write("transit_search.yaml")
	if got := voiceScriptOnDisk(yaml, true); got != "" {
		t.Errorf("no script yet, got %q", got)
	}
	plain := write("voice.py")
	if got := voiceScriptOnDisk(yaml, true); got != plain {
		t.Errorf("a custom package's voice.py: got %q", got)
	}
	if got := voiceScriptOnDisk(yaml, false); got != "" {
		t.Errorf("a bundled directory's voice.py belongs to no one type, got %q", got)
	}
	named := write("transit_search.voice.py")
	if got := voiceScriptOnDisk(yaml, true); got != named {
		t.Errorf("<type>.voice.py comes first, got %q", got)
	}
	// A custom package is a link (custom-types/<plugin> → customs/<plugin>):
	// its script is named by where it really is, which a voice sandbox, seeing
	// only that directory, can open.
	linked := filepath.Join(t.TempDir(), "plugin")
	if err := os.Symlink(dir, linked); err != nil {
		t.Fatal(err)
	}
	if got := voiceScriptOnDisk(filepath.Join(linked, "transit_search.yaml"), true); got != named {
		t.Errorf("through a linked package, got %q, want %q", got, named)
	}

	savedDir := voiceScriptDir
	defer func() { voiceScriptDir = savedDir }()
	voiceScriptDir = func() string { return filepath.Join(dir, "cache") }
	fsys := fstest.MapFS{
		"want_types/system/checklist.yaml":     {Data: []byte("wantType: {}")},
		"want_types/system/checklist.voice.py": {Data: []byte("print('{\"say\": \"hi\"}')")},
		"want_types/system/weather.yaml":       {Data: []byte("wantType: {}")},
	}
	out := voiceScriptEmbedded(fsys, "want_types/system/checklist.yaml")
	if out == "" {
		t.Fatal("bundled script not found")
	}
	if filepath.Base(out) != "checklist.voice.py" || !strings.HasPrefix(out, filepath.Join(dir, "cache")+string(filepath.Separator)) {
		t.Errorf("written to %s", out)
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != "print('{\"say\": \"hi\"}')" {
		t.Errorf("written out as %q (%v)", data, err)
	}
	if got := voiceScriptEmbedded(fsys, "want_types/system/weather.yaml"); got != "" {
		t.Errorf("weather has no script, got %q", got)
	}
}

// The checklist's own script, run by python3 the way the engine runs it.
func TestChecklistVoiceScript(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	script, err := filepath.Abs("../bundled/want_types/system/checklist.voice.py")
	if err != nil {
		t.Fatal(err)
	}
	run := func(items any) any {
		in, _ := json.Marshal(map[string]any{"state": map[string]any{"items": items}})
		out, err := exec.Command("python3", script, string(in)).Output()
		if err != nil {
			t.Fatalf("script failed: %v", err)
		}
		var res map[string]any
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("output %q: %v", out, err)
		}
		return res["say"]
	}
	items := []map[string]any{{"text": "a", "done": true}, {"text": "b", "done": false}, {"text": "c", "done": false}}
	if got := run(items); got != "あと2個残ってるよ" {
		t.Errorf("two left: %v", got)
	}
	if got := run([]map[string]any{{"text": "a", "done": true}}); got != "全部終わった！" {
		t.Errorf("none left: %v", got)
	}
	if got := run(`[{"text": "a", "done": false}]`); got != "あと1個残ってるよ" {
		t.Errorf("items as a JSON string: %v", got)
	}
	if got := run([]any{}); got != nil {
		t.Errorf("an empty list says nothing: %v", got)
	}
}

// The weather's own script: how today feels, not the numbers again.
func TestWeatherVoiceScript(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	script, err := filepath.Abs("../bundled/want_types/system/weather.voice.py")
	if err != nil {
		t.Fatal(err)
	}
	run := func(state map[string]any) any {
		input := map[string]any{"state": state}
		if a, ok := state["_answer"]; ok {
			input["event"] = map[string]any{"kind": VoiceEventOutput, "result": a}
		}
		in, _ := json.Marshal(input)
		out, err := exec.Command("python3", script, string(in)).Output()
		if err != nil {
			t.Fatalf("script failed: %v", err)
		}
		var res map[string]any
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("output %q: %v", out, err)
		}
		return res["say"]
	}
	got := fmt.Sprint(run(map[string]any{
		"weather_text":      "快晴 21°C (湿度 73%) (最高 23° / 最低 12°)",
		"weather_condition": "sunny",
	}))
	if got != "[いい天気！ 21°でぽかぽかあったかいよ 21°でぽかぽかあったかいよ、朝晩は冷えるよ（最低12°）]" {
		t.Errorf("a warm clear day: %v", got)
	}
	if got := fmt.Sprint(run(map[string]any{"weather_text": "雨 3°C", "weather_condition": "rain"})); got != "[傘を忘れないでね、3°でさむい… ぶるぶる]" {
		t.Errorf("a cold rainy day: %v", got)
	}
	// A new answer is read as the news, over what the state still says.
	if got := fmt.Sprint(run(map[string]any{"weather_text": "雨 3°C", "weather_condition": "sunny", "_answer": "快晴 26°C"})); got != "[いい天気！ 26°で今日は暑いね]" {
		t.Errorf("the news: %v", got)
	}
	if got := run(map[string]any{"weather_text": "", "error": "timeout"}); fmt.Sprint(got) != "[今日は空が見えなかった]" {
		t.Errorf("a failed fetch: %v", got)
	}
	if got := run(map[string]any{}); got != nil {
		t.Errorf("not fetched yet says nothing: %v", got)
	}
}

func TestSpaceSentences(t *testing.T) {
	for in, want := range map[string]string{
		"雪だ！足元に気をつけて":    "雪だ！ 足元に気をつけて",
		"倒しました。want を再開": "倒しました。 want を再開",
		"雷が鳴ってる…こわい":     "雷が鳴ってる… こわい",
		"守りきった！ 3 体":     "守りきった！ 3 体",
		"えっ！？本当":         "えっ！？ 本当",
		"「できた！」と言った":     "「できた！」と言った",
		"……ちょっと気になる":     "……ちょっと気になる",
		"できたよ":           "できたよ",
		"終わった。":          "終わった。",
		"Done!Next":      "Done! Next",
		"v1.2 です":        "v1.2 です",
	} {
		if got := SpaceSentences(in); got != want {
			t.Errorf("SpaceSentences(%q) = %q, want %q", in, got, want)
		}
	}
}

// A script hears its asker's home, and says it again when the home changes
// though the want did not.
func TestWantVoiceHearsTheHome(t *testing.T) {
	savedRun, savedHome := runVoiceScript, WantHomeOf
	defer func() { runVoiceScript, WantHomeOf = savedRun, savedHome }()

	runVoiceScript = func(_ context.Context, _ string, input []byte) (map[string]any, error) {
		var got map[string]any
		_ = json.Unmarshal(input, &got)
		if h, ok := got["home"].(map[string]any); ok {
			return map[string]any{"say": fmt.Sprintf("いつもの%v", h["place"])}, nil
		}
		return map[string]any{"say": "ふつう"}, nil
	}
	w := voiceWant(t, "home", 1, time.Now())
	if say := WantVoice(context.Background(), w, "voice.py").Say; say != "ふつう" {
		t.Errorf("no home: say = %q", say)
	}
	WantHomeOf = func(*Want) map[string]any { return map[string]any{"place": "中野坂上"} }
	if say := WantVoice(context.Background(), w, "voice.py").Say; say != "いつもの中野坂上" {
		t.Errorf("home: say = %q", say)
	}
}

func TestEventVoiceLines(t *testing.T) {
	got := EventVoiceLines("ja", VoiceEventHearFar, map[string]string{"from": "持ち物"})
	if len(got) == 0 || got[0] != "持ち物 が遠くて聞こえなくなった" {
		t.Fatalf("hear_far = %q", got)
	}
	// A language with no book is said in the default one.
	if en := EventVoiceLines("en", VoiceEventHearGained, map[string]string{"from": "x"}); len(en) == 0 || en[0] != "x が聞こえるようになった" {
		t.Fatalf("fallback = %q", en)
	}
	// An event with nothing said by default says nothing.
	if out := EventVoiceLines("ja", VoiceEventOutput, nil); out != nil {
		t.Fatalf("output = %q, want none", out)
	}
}

// What a want says carries how it feels, and it is kept in its state (mood).
func TestWantVoiceKeepsItsMood(t *testing.T) {
	base := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
	w := voiceWant(t, "failing", 3, base)
	w.SetStatus(WantStatusFailed)
	line := WantVoice(context.Background(), w, "")
	if line.Mood == "" {
		t.Fatalf("a failed want's line has no mood: %+v", line)
	}
	if got, _ := w.GetStateString(MoodState, ""); got != line.Mood {
		t.Fatalf("mood in state = %q, want %q (its line's)", got, line.Mood)
	}
}
