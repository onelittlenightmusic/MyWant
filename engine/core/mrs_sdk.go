package mywant

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The Python SDK (the `mywant` package, pysdk/mywant), for plugin scripts.
//
// A plugin script is called for one want at a time, and the SDK is how it
// knows which: `mywant.current()` is that want — its id, name, params,
// labels, its state as it is now (imports included) — with a client already
// pointed at this server. What the script says about its OWN want — stop
// itself, move its own tile — comes back as a directive line ("_control",
// "_tile"), and the agent applies it to that want and no other.
//
// The package lives here, in pysdk/ (client-py/ packages this same directory
// for pip), and is embedded and written out once to a directory every
// interpreter the engine starts has on its PYTHONPATH.

//go:embed pysdk/mywant/*.py
var pySDK embed.FS

// PluginServerURL is this server, for the SDK a plugin script is handed —
// set by the server as it starts. Scripts run beside it, so its own address.
var PluginServerURL = ""

var (
	pySDKOnce sync.Once
	pySDKDir  string
	pySDKMu   sync.Mutex
)

// pySDKPath writes the SDK out (once per version) and is the directory that
// holds the `mywant` package; "" when it cannot be written.
//
// It is checked on every call (one stat): macOS empties what has lain in the
// temp directory for days and leaves the folders, so a server running that
// long found an empty package — and, since the folder was still there, could
// not put it back (the rename onto it failed) until it was restarted.
func pySDKPath() string {
	pySDKOnce.Do(func() {
		h := sha256.New()
		_ = fs.WalkDir(pySDK, "pysdk", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := pySDK.ReadFile(p)
				h.Write([]byte(p))
				h.Write(b)
			}
			return nil
		})
		pySDKDir = filepath.Join(os.TempDir(), "mywant-pysdk-"+hex.EncodeToString(h.Sum(nil)[:6]))
	})
	if pySDKWhole(pySDKDir) {
		return pySDKDir
	}
	pySDKMu.Lock()
	defer pySDKMu.Unlock()
	if pySDKWhole(pySDKDir) {
		return pySDKDir
	}
	dir := pySDKDir
	tmp := dir + fmt.Sprintf(".%d.tmp", os.Getpid())
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Join(tmp, "mywant"), 0o755); err != nil {
		return ""
	}
	err := fs.WalkDir(pySDK, "pysdk", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, rerr := pySDK.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		return os.WriteFile(filepath.Join(tmp, strings.TrimPrefix(p, "pysdk/")), b, 0o644)
	})
	if err != nil {
		_ = os.RemoveAll(tmp)
		return ""
	}
	_ = os.RemoveAll(dir) // what is left of it, emptied
	if err := os.Rename(tmp, dir); err != nil {
		_ = os.RemoveAll(tmp) // another process wrote it first
	}
	if !pySDKWhole(dir) {
		return ""
	}
	return dir
}

// pySDKWhole: the written-out package is there, every file of it.
func pySDKWhole(dir string) bool {
	whole := true
	_ = fs.WalkDir(pySDK, "pysdk", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !whole {
			return nil
		}
		if _, serr := os.Stat(filepath.Join(dir, strings.TrimPrefix(p, "pysdk/"))); serr != nil {
			whole = false
		}
		return nil
	})
	return whole
}

// mrsPythonEnv is env with the SDK on PYTHONPATH (ahead of what was there).
func mrsPythonEnv(env []string) []string {
	dir := pySDKPath()
	if dir == "" {
		return env
	}
	out := make([]string, 0, len(env)+1)
	had := false
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PYTHONPATH="); ok {
			had = true
			if v != "" {
				kv = "PYTHONPATH=" + dir + string(os.PathListSeparator) + v
			} else {
				kv = "PYTHONPATH=" + dir
			}
		}
		out = append(out, kv)
	}
	if !had {
		out = append(out, "PYTHONPATH="+dir)
	}
	return out
}

// mrsContextEnv is the want a call runs for, as the environment a spawned
// script's SDK reads (mywant/plugin.py: _from_env).
func mrsContextEnv(c map[string]any) []string {
	if c == nil {
		return nil
	}
	str := func(k string) string { s, _ := c[k].(string); return s }
	jsList := func(k string) string {
		b, err := json.Marshal(c[k])
		if err != nil || c[k] == nil {
			return "[]"
		}
		return string(b)
	}
	js := func(k string) string {
		b, err := json.Marshal(c[k])
		if err != nil || c[k] == nil {
			return "{}"
		}
		return string(b)
	}
	env := []string{
		"MYWANT_WANT_ID=" + str("want_id"),
		"MYWANT_WANT_NAME=" + str("want_name"),
		"MYWANT_WANT_TYPE=" + str("want_type"),
		"MYWANT_WANT_STATE=" + js("state"),
		"MYWANT_WANT_MEMO=" + js("memo"),
		"MYWANT_WANT_HEARD=" + jsList("heard"),
		"MYWANT_WANT_PARAMS=" + js("params"),
		"MYWANT_WANT_LABELS=" + js("labels"),
	}
	if srv, ok := c["server"].(map[string]any); ok {
		if u, _ := srv["url"].(string); u != "" {
			env = append(env, "MYWANT_URL="+u)
		}
	}
	// The trace the call is in (trace.go), as OpenTelemetry's SDKs read it.
	if tp := str("traceparent"); tp != "" {
		env = append(env, "TRACEPARENT="+tp)
	}
	return env
}

// MRSWantContext is the want a plugin call runs for, as its SDK is handed
// it: who it is, its params, labels, and its state now — imported values
// resolved — and this server.
func MRSWantContext(want *Want) map[string]any {
	params := map[string]any{}
	for k := range want.GetSpec().Params {
		if v, ok := want.GetParameter(k); ok {
			params[k] = v
		}
	}
	md := want.GetMetadata()
	return map[string]any{
		"want_id":   md.ID,
		"want_name": md.Name,
		"want_type": md.Type,
		"state":     want.GetAllState(),
		"memo":      wantMemo(want),
		"heard":     heardForScript(md.ID),
		"params":    params,
		"labels":    md.Labels,
		"server":    map[string]any{"url": PluginServerURL},
	}
}

// mrsDirective hands a directive line to opt.OnDirective and says whether
// obj was one (so never progress, never the result).
func mrsDirective(obj map[string]any, opt MRSRunOptions) bool {
	_, control := obj["_control"]
	_, tile := obj["_tile"]
	_, timing := obj["_timing"]
	_, wake := obj["_wake_at"]
	_, memo := obj["_memo"]
	_, say := obj["_say"]
	if !control && !tile && !timing && !wake && !memo && !say {
		return false
	}
	if opt.OnDirective != nil {
		opt.OnDirective(obj)
	}
	return true
}

// MRSApplyDirective does what a plugin script asked of its own want: stop
// itself ("_control": "suspend"), move its own tile ("_tile": {x, y}), or say
// its answer came at a timing ("_timing": "album"), or run again at a time
// ("_wake_at": "2026-11-21T18:45:00+09:00"), or keep something for its next
// run ("_memo": {"soon_told": "…"}), or say a line, maybe in answer to a
// murmur it heard ("_say": {"text": "…", "reply_to": "<murmur id>"}).
// Only ever that want — nothing in the line names another.
func MRSApplyDirective(want *Want, obj map[string]any) {
	if c, _ := obj["_control"].(string); c != "" {
		trigger := map[string]ControlTrigger{
			"suspend": ControlTriggerSuspend,
			"resume":  ControlTriggerResume,
			"restart": ControlTriggerRestart,
			"stop":    ControlTriggerStop,
		}[c]
		if trigger == "" {
			want.StoreLog("[MRS] unknown _control %q; ignored", c)
		} else {
			reason, _ := obj["_reason"].(string)
			_ = want.SendControlCommand(&ControlCommand{
				Trigger: trigger, WantID: want.Metadata.ID, Timestamp: time.Now(), Reason: reason,
			})
		}
	}
	// Its answer came at one of its type's timings (Want.Timing): a name, or
	// several.
	switch t := obj["_timing"].(type) {
	case string:
		want.Timing(t)
	case []any:
		for _, name := range t {
			if s, ok := name.(string); ok {
				want.Timing(s)
			}
		}
	}
	// Progress again at a time of its own (Want.WakeAt): RFC3339, "" to take
	// it back.
	if w, ok := obj["_wake_at"].(string); ok {
		if w = strings.TrimSpace(w); w == "" {
			want.WakeAt(time.Time{})
		} else if at, err := time.Parse(time.RFC3339, w); err == nil {
			want.WakeAt(at)
		} else {
			want.StoreLog("[MRS] _wake_at %q is not RFC3339; ignored", w)
		}
	}
	// What it keeps for its next run (a dict merged into its memo; a key
	// set to null is let go) — handed back in MYWANT_WANT_MEMO.
	if m, ok := obj["_memo"].(map[string]any); ok {
		rememberMemo(want, m)
	}
	// A line said, maybe in answer to a murmur it heard ({"_say": {"text",
	// "reply_to"}}, or a plain string).
	switch v := obj["_say"].(type) {
	case string:
		want.StoreState("say", v)
	case map[string]any:
		text, _ := v["text"].(string)
		if replyTo, _ := v["reply_to"].(string); replyTo != "" {
			want.SayInReply(HeardMurmur{MurmurID: replyTo}, text)
		} else if text != "" {
			want.StoreState("say", text)
		}
	}
	if t, ok := obj["_tile"].(map[string]any); ok {
		cb := GetGlobalChainBuilder()
		x, okX := t["x"].(float64)
		y, okY := t["y"].(float64)
		if cb != nil && okX && okY {
			_ = cb.QueueWantSetAnnotation(want.Metadata.ID, "mywant.io/canvas-x", fmt.Sprintf("%d", int(x)))
			_ = cb.QueueWantSetAnnotation(want.Metadata.ID, "mywant.io/canvas-y", fmt.Sprintf("%d", int(y)))
		}
	}
}

// MemoState is the state field a want keeps its plugin's memo in: what the
// script asked to have back on its next run ({"_memo": {…}}), with nothing to
// declare in the type — not one of its fields, so a restart leaves it.
const MemoState = "memo"

// wantMemo is the want's memo, a copy; empty when it has none.
func wantMemo(want *Want) map[string]any {
	out := map[string]any{}
	if v, ok := want.State.Load(MemoState); ok {
		if m, ok := v.(map[string]any); ok {
			for k, x := range m {
				out[k] = x
			}
		}
	}
	return out
}

// rememberMemo merges m into the want's memo: a key set to null is let go.
func rememberMemo(want *Want, m map[string]any) {
	memo := wantMemo(want)
	for k, v := range m {
		if v == nil {
			delete(memo, k)
		} else {
			memo[k] = v
		}
	}
	want.StoreState(MemoState, memo)
}

