package types

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	. "mywant/engine/core"
)

// agent_gmail — Gmail, through its API (gmail/v1), with the server's one
// Google token (google_token.go: shared with the Drive backup and the
// calendar). One want of the type does what three did, through the browser:
// it keeps the unread mail of a label (IMPORTANT by default) — how many, the
// newest few — and its capabilities mark one read, every one read, keep one
// as a memo (RegisterCapabilityAction), or open Gmail (goto). What it heard
// of another want — a reservation changed, a train late — it looks for in
// the mail it holds (its hearer).

const (
	gmailAgentName = "agent_gmail"
	gmailScope     = "https://www.googleapis.com/auth/gmail.modify"
	gmailType      = "gmail"
	// gmailShown: how many of the newest unread it keeps (its card, its answer).
	gmailShown = 20
	// gmailPiledUp: this many unread or more is piled up.
	gmailPiledUp = 20
	// gmailNewFor: a mail that came this lately, and was not here before, is new.
	gmailNewFor = 30 * time.Minute
	// gmailMemos: how many memos it keeps.
	gmailMemos = 50
	gmailWeb   = "https://mail.google.com/mail/u/0/"
)

// Overridden in tests.
var (
	gmailAPIBase = "https://gmail.googleapis.com/gmail/v1/users/me"
	gmailAccess  = googleAccess
	gmailNow     = time.Now
)

func init() {
	RegisterWithInit(func() {
		RegisterDoAgent(gmailAgentName, executeGmail)
		RegisterCapabilityAction(gmailType, "mark_read", gmailMarkRead)
		RegisterCapabilityAction(gmailType, "mark_all_read", gmailMarkAllRead)
		RegisterCapabilityAction(gmailType, "memo", gmailMemo)
		RegisterHearer(gmailType, gmailHear)
	})
	googleScopes = append(googleScopes, gmailScope)
}

// gmailMail is one unread mail, as it is kept and shown.
type gmailMail struct {
	No          int    `json:"no"`
	ID          string `json:"id"`
	ThreadID    string `json:"thread_id"`
	Sender      string `json:"sender"`
	SenderEmail string `json:"sender_email,omitempty"`
	Subject     string `json:"subject"`
	Snippet     string `json:"snippet,omitempty"`
	At          string `json:"at"`   // RFC3339
	Date        string `json:"date"` // as a person reads it: 12:58, 昨日, 12/18
	URL         string `json:"url"`
}

func gmailLabel(want *Want) string {
	if l := strings.TrimSpace(GetCurrent(want, "label", "")); l != "" {
		return l
	}
	return "IMPORTANT"
}

func executeGmail(ctx context.Context, want *Want) error {
	c, err := gmailClientFor(ctx, want)
	if err != nil {
		return gmailWaitOrFail(want, "token", err)
	}
	label := gmailLabel(want)
	var lab struct {
		MessagesUnread int `json:"messagesUnread"`
	}
	if err := c.do("GET", "/labels/"+url.PathEscape(label), nil, &lab); err != nil {
		return gmailWaitOrFail(want, "label", err)
	}
	mails, err := c.unread(label, gmailShown)
	if err != nil {
		return gmailWaitOrFail(want, "list", err)
	}
	now := gmailNow()
	prev := map[string]bool{}
	for _, id := range GetCurrent(want, "seen_ids", []any{}) {
		prev[fmt.Sprint(id)] = true
	}
	hasNew := false
	if len(mails) > 0 && len(prev) > 0 && !prev[mails[0].ID] {
		if at, err := time.Parse(time.RFC3339, mails[0].At); err == nil && now.Sub(at) <= gmailNewFor {
			hasNew = true
		}
	}
	seen := make([]any, 0, len(mails))
	list := make([]any, 0, len(mails))
	for _, m := range mails {
		seen = append(seen, m.ID)
		list = append(list, gmailAsMap(m))
	}
	count := lab.MessagesUnread
	want.SetCurrent("count", count)
	want.SetCurrent("emails", list)
	want.SetCurrent("seen_ids", seen)
	want.SetCurrent("piling_up", count >= gmailPiledUp)
	want.SetCurrent("has_new", hasNew)
	first := gmailMail{URL: gmailWeb + "#imp"}
	if len(mails) > 0 {
		first = mails[0]
	}
	want.SetCurrent("first_sender", first.Sender)
	want.SetCurrent("first_subject", first.Subject)
	want.SetCurrent("first_date", first.Date)
	want.SetCurrent("first_thread_id", first.ThreadID)
	want.SetCurrent("first_url", first.URL)
	want.SetCurrent("inbox_url", gmailWeb+"#search/"+url.PathEscape("is:unread label:"+strings.ToLower(label)))
	want.SetCurrent("checked_at", now.Format(time.RFC3339))
	want.SetCurrent("gmail_status", "done")
	want.SetCurrent("error", "")
	summary := "新しいメールはありません"
	if count > 0 {
		summary = fmt.Sprintf("未読%d通。いちばん新しいのは%sから「%s」", count, first.Sender, first.Subject)
	}
	want.SetCurrent("summary", summary)
	want.StoreLog("[GMAIL] %s", summary)
	return nil
}

func gmailAsMap(m gmailMail) map[string]any {
	data, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out
}

// gmailWaitOrFail: the person to allow Gmail first, or a failure said.
func gmailWaitOrFail(want *Want, stage string, err error) error {
	if errors.Is(err, errGoogleConsent) {
		if GetCurrent(want, "auth_url", "") == "" {
			_ = googleAskConsent(want, gmailScope)
		}
		want.AskPerson("Gmail の許可", []Proposal{{
			ID:      "consent",
			Ask:     "Gmail を見るには Google の許可が要ります。このページで許可してください：" + GetCurrent(want, "auth_url", ""),
			Choices: []ProposalChoice{{Label: "許可しました", Action: ProposeRestart}, {Label: "あとで"}},
		}})
		want.SetCurrent("gmail_status", "waiting_auth")
		want.SetCurrent("summary", "Gmail への許可が要ります（auth_url を開いてください）")
		return nil
	}
	msg := fmt.Sprintf("%s: %v", stage, err)
	want.SetCurrent("gmail_status", "failed")
	want.SetCurrent("error", msg)
	want.StoreLog("[GMAIL] %s", msg)
	want.TellFailure(msg)
	return nil
}

// ── the API ─────────────────────────────────────────────────────────────────

type gmailClient struct {
	ctx   context.Context
	token string
}

func gmailClientFor(ctx context.Context, want *Want) (*gmailClient, error) {
	token, err := gmailAccess(ctx, want, gmailScope)
	if err != nil {
		return nil, err
	}
	return &gmailClient{ctx: ctx, token: token}, nil
}

type gmailHTTPError struct {
	status int
	body   string
}

func (e gmailHTTPError) Error() string {
	return fmt.Sprintf("gmail HTTP %d: %s", e.status, truncate(e.body, 200))
}

func (c *gmailClient) do(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(c.ctx, method, gmailAPIBase+path, rd)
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
		return gmailHTTPError{resp.StatusCode, string(data)}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// unreadIDs: the ids of the unread mail in label, newest first, up to max.
func (c *gmailClient) unreadIDs(label string, max int) ([]string, error) {
	var ids []string
	page := ""
	for len(ids) < max {
		q := url.Values{"labelIds": {label, "UNREAD"}, "maxResults": {strconv.Itoa(min(500, max-len(ids)))}}
		if page != "" {
			q.Set("pageToken", page)
		}
		var res struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := c.do("GET", "/messages?"+q.Encode(), nil, &res); err != nil {
			return nil, err
		}
		for _, m := range res.Messages {
			ids = append(ids, m.ID)
		}
		if res.NextPageToken == "" {
			break
		}
		page = res.NextPageToken
	}
	return ids, nil
}

// unread: the newest unread mail in label, read for who, what and when.
func (c *gmailClient) unread(label string, n int) ([]gmailMail, error) {
	ids, err := c.unreadIDs(label, n)
	if err != nil {
		return nil, err
	}
	out := make([]gmailMail, 0, len(ids))
	for i, id := range ids {
		var msg struct {
			ID           string `json:"id"`
			ThreadID     string `json:"threadId"`
			Snippet      string `json:"snippet"`
			InternalDate string `json:"internalDate"`
			Payload      struct {
				Headers []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"headers"`
			} `json:"payload"`
		}
		q := url.Values{"format": {"metadata"}, "metadataHeaders": {"From", "Subject"}}
		if err := c.do("GET", "/messages/"+url.PathEscape(id)+"?"+q.Encode(), nil, &msg); err != nil {
			return nil, err
		}
		m := gmailMail{No: i + 1, ID: msg.ID, ThreadID: msg.ThreadID, Snippet: truncate(msg.Snippet, 140),
			URL: gmailWeb + "#all/" + msg.ThreadID}
		for _, h := range msg.Payload.Headers {
			switch strings.ToLower(h.Name) {
			case "from":
				m.Sender, m.SenderEmail = gmailSender(h.Value)
			case "subject":
				m.Subject = strings.TrimSpace(h.Value)
			}
		}
		if m.Subject == "" {
			m.Subject = "(件名なし)"
		}
		if ms, err := strconv.ParseInt(msg.InternalDate, 10, 64); err == nil {
			at := time.UnixMilli(ms).In(time.Local)
			m.At = at.Format(time.RFC3339)
			m.Date = gmailDay(at, gmailNow())
		}
		out = append(out, m)
	}
	return out, nil
}

// gmailSender is a From header as a name (else the address) and the address.
func gmailSender(from string) (string, string) {
	if a, err := mail.ParseAddress(from); err == nil {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = a.Address
		}
		return name, a.Address
	}
	return strings.Trim(strings.TrimSpace(from), `"`), ""
}

// gmailDay is when a mail came, as a person reads it: the time today, 昨日,
// else the date.
func gmailDay(at, now time.Time) string {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !at.Before(today):
		return at.Format("15:04")
	case !at.Before(today.AddDate(0, 0, -1)):
		return "昨日"
	}
	return fmt.Sprintf("%d/%d", int(at.Month()), at.Day())
}

// ── its capabilities, done ─────────────────────────────────────────────────

// gmailPick is the mail a question names: by its number in the list kept
// (「3」「3通目」), else by its id.
func gmailPick(want *Want, question string) (map[string]any, error) {
	list := GetCurrent(want, "emails", []any{})
	q := strings.TrimSpace(question)
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		if r >= '０' && r <= '９' {
			return r - '０' + '0'
		}
		return -1
	}, strings.SplitN(q, ":", 2)[0])
	for _, x := range list {
		m, _ := x.(map[string]any)
		if m == nil {
			continue
		}
		if digits != "" && fmt.Sprint(m["no"]) == digits {
			return m, nil
		}
		if q != "" && (m["id"] == q || m["thread_id"] == q) {
			return m, nil
		}
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("未読のメールはありません")
	}
	return nil, fmt.Errorf("どのメールか分かりません：何通目か（1〜%d）で教えてください", len(list))
}

func gmailMarkRead(ctx context.Context, want *Want, question string) (string, error) {
	m, err := gmailPick(want, question)
	if err != nil {
		return "", err
	}
	c, err := gmailClientFor(ctx, want)
	if err != nil {
		return "", err
	}
	if err := c.do("POST", "/messages/"+url.PathEscape(fmt.Sprint(m["id"]))+"/modify", map[string]any{"removeLabelIds": []string{"UNREAD"}}, nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("%sからの「%s」を既読にしました", m["sender"], m["subject"]), nil
}

func gmailMarkAllRead(ctx context.Context, want *Want, _ string) (string, error) {
	c, err := gmailClientFor(ctx, want)
	if err != nil {
		return "", err
	}
	ids, err := c.unreadIDs(gmailLabel(want), 5000)
	if err != nil {
		return "", err
	}
	for i := 0; i < len(ids); i += 1000 {
		j := min(i+1000, len(ids))
		if err := c.do("POST", "/messages/batchModify", map[string]any{"ids": ids[i:j], "removeLabelIds": []string{"UNREAD"}}, nil); err != nil {
			return "", err
		}
	}
	if len(ids) == 0 {
		return "未読のメールはありませんでした", nil
	}
	return fmt.Sprintf("%d通を既読にしました", len(ids)), nil
}

// gmailMemo keeps one mail as a memo (what the gmail_memo type was): who,
// what, its page, and a word said of it (「3: 打ち合わせの日程」).
func gmailMemo(_ context.Context, want *Want, question string) (string, error) {
	m, err := gmailPick(want, question)
	if err != nil {
		return "", err
	}
	note := ""
	if parts := strings.SplitN(question, ":", 2); len(parts) == 2 {
		note = strings.TrimSpace(parts[1])
	}
	memo := map[string]any{"id": m["id"], "thread_id": m["thread_id"], "sender": m["sender"], "subject": m["subject"],
		"url": m["url"], "note": note, "at": gmailNow().Format(time.RFC3339)}
	memos := append([]any{memo}, GetCurrent(want, "memos", []any{})...)
	if len(memos) > gmailMemos {
		memos = memos[:gmailMemos]
	}
	want.SetCurrent("memos", memos)
	return fmt.Sprintf("「%s」を残しました", m["subject"]), nil
}

// ── what it heard ──────────────────────────────────────────────────────────

// gmailHear: what another want said, looked for in the mail it holds — the
// speaker's words (its name, its type, the place it names) against each
// unread mail's sender and subject. Found, said; not, a look at the mail
// again proposed.
func gmailHear(in HearerInput) HearerOutput {
	words := gmailHearWords(in.Heard)
	list, _ := in.Want.State["emails"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		if m == nil {
			continue
		}
		hay := strings.ToLower(fmt.Sprint(m["sender"], " ", m["sender_email"], " ", m["subject"]))
		for _, w := range words {
			if strings.Contains(hay, w) {
				return HearerOutput{Say: fmt.Sprintf("%sから「%s」が届いてるよ", m["sender"], m["subject"]), Topic: "gmail"}
			}
		}
	}
	if len(words) == 0 {
		return HearerOutput{}
	}
	return HearerOutput{Topic: "gmail", Proposals: []Proposal{{
		ID:     "look-again",
		Action: ProposeRestart,
		Ask:    fmt.Sprintf("「%s」に関わるメールを、受信箱で探し直す？", in.Heard.FromName),
	}}}
}

// gmailHearWords are the words a mail about what was said would carry: the
// speaker's name and type (a type's words split at _), and the place it
// named — lowercased, short ones left out.
func gmailHearWords(h HeardMurmur) []string {
	var out []string
	add := func(s string) {
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return r == '_' || r == '-' || r == ' ' || r == '/' || r == '→'
		}) {
			if len([]rune(w)) >= 3 && w != "instance" && w != "check" && w != "list" && w != "available" && w != "search" {
				out = append(out, w)
			}
		}
	}
	add(h.FromName)
	add(h.FromType)
	if p := h.Labels[MurmurLabelPlace]; p != "" {
		add(p)
	}
	return out
}
