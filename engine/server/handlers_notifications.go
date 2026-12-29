package server

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
)

// ── Notifications ─────────────────────────────────────────────────────────────
//
// The GUI speaks every transient notice through the robot's speech bubble; each
// one is posted here so the Logs page can show what the user was told, on any
// device. See NotificationStore.

// recordNotification handles POST /api/v1/notifications
func (s *Server) recordNotification(w http.ResponseWriter, r *http.Request) {
	var entry NotificationEntry
	if err := json.NewDecoder(r.Body).Decode(&entry); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid notification payload", err.Error())
		return
	}
	if entry.Message == "" {
		s.JSONError(w, r, http.StatusBadRequest, "notification message is required", "")
		return
	}
	// The client supplies neither — stamping is the server's job, so entries
	// stay ordered by one clock even when devices disagree about the time.
	entry.ID = ""
	entry.At = ""

	if err := s.notifications.Record(entry); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to record notification", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getNotifications handles GET /api/v1/notifications[?limit=N] (most-recent first)
func (s *Server) getNotifications(w http.ResponseWriter, r *http.Request) {
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	entries := s.notifications.All(limit)
	s.JSONResponse(w, http.StatusOK, map[string]any{"notifications": entries, "count": len(entries)})
}

// clearNotifications handles DELETE /api/v1/notifications
func (s *Server) clearNotifications(w http.ResponseWriter, r *http.Request) {
	if err := s.notifications.Clear(); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to clear notifications", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ── per-want alerts ─────────────────────────────────────────────────────────
//
// A "want alert" is a deliberate, persistent notice tied to one want: it badges
// the want's tile and minimap cell until the want is opened. want_achieved
// raises one automatically (see RegisterAchievementCallback); a want agent or
// the system can raise one directly via POST /wants/{id}/notify.

// notifyWant handles POST /api/v1/wants/{id}/notify — body {message, title?}.
func (s *Server) notifyWant(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var body struct {
		Message string `json:"message"`
		Title   string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Message == "" {
		s.JSONError(w, r, http.StatusBadRequest, "message is required", "")
		return
	}
	if err := s.notifications.Record(NotificationEntry{
		Message:    body.Message,
		Kind:       "alert",
		TargetType: "want",
		TargetID:   id,
	}); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to record", err.Error())
		return
	}

	title := body.Title
	if title == "" {
		if want, _, found := s.globalBuilder.FindWantByID(id); found && want.Metadata.Name != "" {
			title = want.Metadata.Name
		} else {
			title = "MyWant"
		}
	}
	s.sendWantPush(id, title, body.Message, "/w/"+id)

	s.JSONResponse(w, http.StatusCreated, map[string]any{"ok": true})
}

// getWantNotifications handles GET /api/v1/wants/{id}/notifications[?limit=N].
func (s *Server) getWantNotifications(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	entries, unread := s.notifications.ForWant(id, limit)
	s.JSONResponse(w, http.StatusOK, map[string]any{"notifications": entries, "unread": unread})
}

// markWantNotificationsRead handles POST /api/v1/wants/{id}/notifications/read
// [?by=near]: near — its words said in full near the person, not opened.
func (s *Server) markWantNotificationsRead(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	by := ""
	if r.URL.Query().Get("by") == "near" {
		by = "near"
	}
	ids, err := s.notifications.MarkWantReadBy(id, by)
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to mark read", err.Error())
		return
	}
	// When, kept as a device's read is: the alert itself says only how, and
	// only while it is among the newest (maxNotifications).
	kept := by
	if kept == "" {
		kept = "opened"
	}
	for _, read := range ids {
		noteNoticeRead(read, kept)
	}
	noticesRead(id, ids)
	s.JSONResponse(w, http.StatusOK, map[string]any{"read": len(ids)})
}

// noticeReadEvent tells every page which murmurs were read — their devices'
// notifications go too (the app, the browser extension).
const noticeReadEvent = "notice_read"

// noticesRead tells the pages the ids read, when any were.
func noticesRead(wantID string, ids []string) {
	if len(ids) == 0 {
		return
	}
	broadcastSSE(noticeReadEvent, map[string]any{"wantId": wantID, "ids": ids})
}

// readNotice handles POST /api/v1/notices/{id}/read {"how": "opened" |
// "dismissed" | "list" | "seen"}: a device's notification of it pressed or swept away,
// or the notice pressed in the notices tab (list) — read,
// on the board too (its "♪" gone) and on the other devices. Only opened
// counts as it having been news (robot_initiative_learn.go).
func (s *Server) readNotice(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	var body struct {
		How string `json:"how"`
		// Who read it: the device (its id, handlers_devices.go) and the
		// character it was read as — kept on the row (row_trace.go).
		Device    string `json:"device"`
		Character string `json:"character"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	by := "dismissed"
	switch body.How {
	case "opened":
		by = ""
	case "list":
		by = "list"
	case "seen":
		// In view in the app's notices for a moment: read, not news.
		by = "seen"
	}
	kept := by
	if kept == "" {
		kept = "opened"
	}
	// What a character heard is read as one: the rest its slot showed too —
	// first, so the slot goes once, not shown again without this one.
	reader := rowReader{How: kept, Device: body.Device, Character: body.Character}
	if body.How != "seen" {
		readHeardWithBy(id, reader)
	} else if reader.Device != "" || reader.Character != "" {
		_ = s.notifications.NoteReadsBy([]string{id}, reader)
	}
	ids, err := s.notifications.MarkReadIDs([]string{id}, by)
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "failed to mark read", err.Error())
		return
	}
	noteNoticeRead(id, kept)
	s.themeNoticeRead(id, kept)
	// A character's notice has no alert: its notifications go all the same.
	if len(ids) == 0 {
		ids = []string{id}
	}
	noticesRead(s.notifications.TargetOf(id), ids)
	s.JSONResponse(w, http.StatusOK, map[string]any{"read": len(ids)})
}

// getUnreadWantCounts handles GET /api/v1/notifications/unread-counts.
func (s *Server) getUnreadWantCounts(w http.ResponseWriter, r *http.Request) {
	counts := s.notifications.UnreadWantCounts()
	total := 0
	for _, c := range counts {
		total += c
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"counts": counts, "total": total, "outputs": s.notifications.UnreadWantOutputs(),
		"messages": s.notifications.UnreadWantMessages(),
	})
}
