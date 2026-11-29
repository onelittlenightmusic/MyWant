package server

import (
	"net/http"
	"time"

	mywant "mywant/engine/core"
)

// GET /api/v1/datatypes/datetime/read?q=明日の朝
//
// How words in a datetime parameter will be read (mywant.ReadWhenWords) — for
// the form to show the instant under the words as they are typed, read by the
// same dictionary the want's creation reads them with (DatetimeWordsHook).
//
//	{"ok": true, "datetime": "2026-11-30T09:00:00+09:00"}
//	{"ok": false}
func (s *Server) readDatetimeWords(w http.ResponseWriter, r *http.Request) {
	t, ok := mywant.ReadWhenWords(r.URL.Query().Get("q"), mywant.PersonNow())
	if !ok {
		s.JSONResponse(w, http.StatusOK, map[string]any{"ok": false})
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"ok": true, "datetime": t.Format(time.RFC3339)})
}
