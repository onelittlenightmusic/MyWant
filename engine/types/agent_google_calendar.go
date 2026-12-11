package types

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	. "mywant/engine/core"
)

// agent_google_calendar — puts on a Google Calendar what another want can
// answer is coming: its reservations, its appointments (want_inquiry.go).
//
// The want is asked for it in words ("ゴルフの予約をカレンダーに登録して" →
// what: ゴルフの予約). Each run it finds the want on the board those words
// name that answers with a time (FindAnswerers) — once found, kept as
// source_want, and looked for again only when that want is gone — asks it
// (Inquire), and makes the calendar agree with the answer: an event for
// each coming item it has not put there, and away with one it put there
// whose item is gone while still to come (cancelled). One that has passed is
// left: it went off the list by happening.
//
// An event it made is marked with the item's key (extendedProperties.private
// mywant_key), so it is never made twice, even with its own record lost.
const googleCalendarAgentName = "agent_google_calendar"

const googleCalendarScope = "https://www.googleapis.com/auth/calendar.events"

// The label an answering capability must give: when each item is.
var googleCalendarNeeds = []string{MurmurLabelTime}

// Overridden in tests.
var (
	calendarAPIBase   = "https://www.googleapis.com/calendar/v3"
	calendarAccess    = googleAccess
	calendarFind      = FindAnswerers
	calendarInquire   = InquireNamedBy
	calendarNow       = time.Now
	calendarKeepEvent = 100 // how many registered events it remembers
)

func init() {
	RegisterWithInit(func() {
		RegisterDoAgent(googleCalendarAgentName, executeGoogleCalendarSync)
	})
}

// calendarEvent is one event it put on the calendar, for one item.
type calendarEvent struct {
	Key     string `json:"key"`
	EventID string `json:"event_id"`
	Title   string `json:"title"`
	Time    string `json:"time"`
	Place   string `json:"place,omitempty"`
	Link    string `json:"link,omitempty"`
}

func executeGoogleCalendarSync(ctx context.Context, want *Want) error {
	what := strings.TrimSpace(GetCurrent(want, "what", ""))

	// Who answers: the one named outright (source), else the one found
	// before, else found now by the words.
	src := strings.TrimSpace(GetCurrent(want, "source", ""))
	capName := ""
	if src == "" {
		src = GetCurrent(want, "source_want", "")
		capName = GetCurrent(want, "source_capability", "")
	}
	var inq *Inquiry
	if src != "" {
		got, err := calendarInquire(src, capName, want.Metadata.Name)
		if err == nil {
			inq = got
		} else {
			want.StoreLog("[GCAL] %s no longer answers (%v): looking again", src, err)
		}
	}
	if inq == nil {
		found, err := calendarFind(what, googleCalendarNeeds)
		if err != nil {
			return calendarFail(want, "find", err)
		}
		switch len(found) {
		case 0:
			want.SetCurrent("candidates", []any{})
			return calendarWait(want, "no_source", fmt.Sprintf("「%s」の予定を答えられる want が盤面にありません", what))
		case 1:
		default:
			names := make([]any, len(found))
			choices := make([]ProposalChoice, len(found))
			for i, a := range found {
				names[i] = a.WantName
				choices[i] = ProposalChoice{Label: a.WantName, Action: ProposeSetParam, Field: "source", Value: a.WantName}
			}
			want.SetCurrent("candidates", names)
			// Which one is the person's to say: asked through the robot.
			want.AskPerson("「"+what+"」のカレンダー登録", []Proposal{{
				ID:  "source",
				Ask: fmt.Sprintf("「%s」はどれのことですか？", what), Choices: choices,
			}})
			return calendarWait(want, "choosing", fmt.Sprintf("「%s」に当たるものが %d つあります。どれか選んでください", what, len(found)))
		}
		got, err := calendarInquire(found[0].WantName, found[0].Capability, want.Metadata.Name)
		if err != nil {
			return calendarFail(want, "inquire", err)
		}
		inq = got
	}
	want.SetCurrent("candidates", []any{})
	want.SetCurrent("source_want", inq.WantName)
	// Nothing waited on any more (which one, or leave at Google).
	defer func() {
		if GetCurrent(want, "sync_status", "") == "done" {
			want.WithdrawAsk()
		}
	}()
	want.SetCurrent("source_capability", inq.Capability)

	token, err := calendarAccess(ctx, want, googleCalendarScope)
	if errors.Is(err, errGoogleConsent) {
		return calendarNeedsConsent(want)
	}
	if err != nil {
		return calendarFail(want, "auth", err)
	}

	cal := &calendarClient{ctx: ctx, token: token, calendar: firstNonEmpty(GetCurrent(want, "calendar_id", ""), "primary")}
	events := calendarEvents(want)
	byKey := map[string]int{}
	for i, e := range events {
		byKey[e.Key] = i
	}
	now := calendarNow()
	duration := calendarDuration(GetCurrent(want, "duration", ""))
	answered := map[string]bool{}
	added, removed := 0, 0
	for _, it := range inq.Items {
		answered[it.Key] = true
		start, ok := calendarTime(it.Labels[MurmurLabelTime])
		if !ok || !start.After(now) {
			continue // no time, or already past: not put on
		}
		if _, ok := byKey[it.Key]; ok {
			continue
		}
		ev, err := cal.ensure(it, inq, what, start, duration)
		if err != nil {
			if errors.Is(err, errGoogleConsent) {
				return calendarNeedsConsent(want)
			}
			return calendarFail(want, "register", err)
		}
		byKey[ev.Key] = len(events)
		events = append(events, ev)
		added++
		want.StoreLog("[GCAL] registered %s (%s)", ev.Title, ev.Time)
	}
	// Gone from the answer while still to come: cancelled. Only from an
	// answer that stands — a want that failed answers nothing it means.
	if inq.Status != WantStatusFailed {
		kept := events[:0]
		for _, e := range events {
			start, ok := calendarTime(e.Time)
			if !answered[e.Key] && ok && start.After(now) {
				if err := cal.delete(e.EventID); err != nil {
					if errors.Is(err, errGoogleConsent) {
						return calendarNeedsConsent(want)
					}
					return calendarFail(want, "unregister", err)
				}
				removed++
				want.StoreLog("[GCAL] removed %s (%s): no longer answered", e.Title, e.Time)
				continue
			}
			kept = append(kept, e)
		}
		events = kept
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Time > events[j].Time })
	if len(events) > calendarKeepEvent {
		events = events[:calendarKeepEvent]
	}
	list := make([]any, len(events))
	for i, e := range events {
		list[i] = map[string]any{"key": e.Key, "event_id": e.EventID, "title": e.Title, "time": e.Time, "place": e.Place, "link": e.Link}
	}
	want.SetCurrent("events", list)
	want.SetCurrent("last_synced_at", now.Format(time.RFC3339))
	want.SetCurrent("summary", fmt.Sprintf("%s から: %d 件登録、%d 件削除", inq.WantName, added, removed))
	want.SetCurrent("error", "")
	want.SetCurrent("sync_status", "done")
	return nil
}

// calendarNeedsConsent: the token on file was not granted the calendar —
// asked for again.
func calendarNeedsConsent(want *Want) error {
	if GetCurrent(want, "auth_url", "") == "" {
		_ = googleAskConsent(want, googleCalendarScope)
	}
	// Waited on: asked through the robot, with the page to allow it on.
	want.AskPerson("Google カレンダーの許可", []Proposal{{
		ID:      "consent",
		Ask:     "カレンダーに登録するには Google の許可が要ります。このページで許可してください：" + GetCurrent(want, "auth_url", ""),
		Choices: []ProposalChoice{{Label: "許可しました", Action: ProposeRestart}, {Label: "あとで"}},
	}})
	return calendarWait(want, "waiting_auth", "Google カレンダーへの許可が要ります（auth_url を開いてください）")
}

// calendarWait: nothing wrong, something to be done first (by the person).
func calendarWait(want *Want, status, why string) error {
	want.SetCurrent("sync_status", status)
	want.SetCurrent("summary", why)
	want.StoreLog("[GCAL] %s: %s", status, why)
	return nil
}

func calendarFail(want *Want, stage string, err error) error {
	msg := fmt.Sprintf("%s: %v", stage, err)
	want.SetCurrent("sync_status", "failed")
	want.SetCurrent("error", msg)
	want.StoreLog("[GCAL] %s", msg)
	want.TellFailure(msg)
	return nil // the next tick tries again
}

func calendarEvents(want *Want) []calendarEvent {
	raw := GetCurrent[any](want, "events", nil)
	if raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var out []calendarEvent
	_ = json.Unmarshal(b, &out)
	return out
}

func calendarTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	return t, err == nil
}

func calendarDuration(s string) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s)); err == nil && d > 0 {
		return d
	}
	return time.Hour
}

// ── Google Calendar ────────────────────────────────────────────────────────

type calendarClient struct {
	ctx      context.Context
	token    string
	calendar string
}

// ensure puts the item on the calendar — or finds it there already, put by
// an earlier run whose record was lost (its mywant_key).
func (c *calendarClient) ensure(it ChangeItem, inq *Inquiry, what string, start time.Time, d time.Duration) (calendarEvent, error) {
	title := firstNonEmpty(it.Labels[ItemLabelTitle], what, inq.WantName)
	ev := calendarEvent{Key: it.Key, Title: title, Time: start.Format(time.RFC3339), Place: it.Labels[MurmurLabelPlace]}

	q := url.Values{}
	q.Set("privateExtendedProperty", "mywant_key="+it.Key)
	q.Set("showDeleted", "false")
	var found struct {
		Items []struct {
			ID       string `json:"id"`
			HTMLLink string `json:"htmlLink"`
		} `json:"items"`
	}
	if err := c.do("GET", "/events?"+q.Encode(), nil, &found); err != nil {
		return ev, err
	}
	if len(found.Items) > 0 {
		ev.EventID, ev.Link = found.Items[0].ID, found.Items[0].HTMLLink
		return ev, nil
	}

	end := start.Add(d)
	if e, ok := calendarTime(it.Labels[ItemLabelEnd]); ok && e.After(start) {
		end = e
	}
	desc := fmt.Sprintf("mywant: %s（%s）から", inq.WantName, inq.Capability)
	body := map[string]any{
		"summary":     title,
		"description": desc,
		"start":       map[string]any{"dateTime": start.Format(time.RFC3339)},
		"end":         map[string]any{"dateTime": end.Format(time.RFC3339)},
		"extendedProperties": map[string]any{"private": map[string]any{
			"mywant_key": it.Key, "mywant_source": inq.WantName,
		}},
	}
	if ev.Place != "" {
		body["location"] = ev.Place
	}
	if u := it.Labels[ItemLabelURL]; u != "" {
		body["source"] = map[string]any{"title": title, "url": u}
		body["description"] = desc + "\n" + u
	}
	var made struct {
		ID       string `json:"id"`
		HTMLLink string `json:"htmlLink"`
	}
	if err := c.do("POST", "/events", body, &made); err != nil {
		return ev, err
	}
	ev.EventID, ev.Link = made.ID, made.HTMLLink
	return ev, nil
}

// delete takes the event off; one already gone is as good.
func (c *calendarClient) delete(id string) error {
	if id == "" {
		return nil
	}
	err := c.do("DELETE", "/events/"+url.PathEscape(id), nil, nil)
	var he calendarHTTPError
	if errors.As(err, &he) && (he.status == http.StatusNotFound || he.status == http.StatusGone) {
		return nil
	}
	return err
}

type calendarHTTPError struct {
	status int
	body   string
}

func (e calendarHTTPError) Error() string {
	return fmt.Sprintf("calendar HTTP %d: %s", e.status, truncate(e.body, 200))
}

func (c *calendarClient) do(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := calendarAPIBase + "/calendars/" + url.PathEscape(c.calendar) + path
	req, err := http.NewRequestWithContext(c.ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		if googleNeedsScope(resp.StatusCode, string(data)) {
			return errGoogleConsent
		}
		return calendarHTTPError{resp.StatusCode, string(data)}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}
