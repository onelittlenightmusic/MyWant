package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

// A picture of the board around a character, taken by something that draws
// the board (a browser with no window, on the Mac) whenever it changes, for a
// screen that cannot draw it itself: the phone's small window over every app
// (Picture in Picture), where the app's own page stops drawing once the app is
// behind. Kept in memory, the latest one for each character; a new one is said
// once, as `board_shot` {character, seq}, so the phone fetches it then and not
// before — nothing is sent while the board stands still.

type boardShot struct {
	data        []byte
	contentType string
	seq         int64
	at          time.Time
}

var (
	boardShotsMu  sync.Mutex
	boardShots    = map[string]*boardShot{}
	boardShotsSeq int64
)

// At most this big: a small window's picture is tens of kilobytes.
const boardShotMaxBytes = 2 << 20

func validBoardShotCharacter(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// putBoardShot handles PUT /api/v1/board-shots/{character}: the body is the
// picture (image/jpeg or image/png).
func (s *Server) putBoardShot(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["character"]
	if !validBoardShotCharacter(id) {
		s.JSONError(w, r, http.StatusBadRequest, "invalid character", "")
		return
	}
	ct := r.Header.Get("Content-Type")
	if ct != "image/jpeg" && ct != "image/png" {
		s.JSONError(w, r, http.StatusUnsupportedMediaType, "a picture: image/jpeg or image/png", "")
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, boardShotMaxBytes+1))
	if err != nil || len(data) == 0 || len(data) > boardShotMaxBytes {
		s.JSONError(w, r, http.StatusBadRequest, "picture missing or too big", "")
		return
	}
	boardShotsMu.Lock()
	boardShotsSeq++
	seq := boardShotsSeq
	boardShots[id] = &boardShot{data: data, contentType: ct, seq: seq, at: time.Now()}
	boardShotsMu.Unlock()
	broadcastSSE("board_shot", map[string]any{"character": id, "seq": seq})
	s.JSONResponse(w, http.StatusOK, map[string]any{"character": id, "seq": seq})
}

// getBoardShot handles GET /api/v1/board-shots/{character}: the latest
// picture, its seq as the ETag (a 304 when it is the one already held).
func (s *Server) getBoardShot(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["character"]
	if !validBoardShotCharacter(id) {
		s.JSONError(w, r, http.StatusBadRequest, "invalid character", "")
		return
	}
	boardShotsMu.Lock()
	shot := boardShots[id]
	boardShotsMu.Unlock()
	if shot == nil {
		s.JSONError(w, r, http.StatusNotFound, "no picture of this character's board yet", "")
		return
	}
	etag := fmt.Sprintf(`"%d"`, shot.seq)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if strings.Contains(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", shot.contentType)
	w.Header().Set("Last-Modified", shot.at.UTC().Format(http.TimeFormat))
	_, _ = w.Write(shot.data)
}
