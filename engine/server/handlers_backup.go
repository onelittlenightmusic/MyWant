package server

// handlers_backup.go — the server's backup (core/backup.go), over HTTP:
//
//	GET  /api/v1/backup                  the backup, as a zip
//	GET  /api/v1/backup/manifest         what it would hold (its content hash: whether anything changed)
//	GET  /api/v1/backup/thing-art/{path} one picture of a thing (kept apart, sent when added or changed)
//	POST /api/v1/backup/restore[?dry_run=1]  a backup zip put back — taken in when the server next starts

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	mywant "mywant/engine/core"

	"github.com/gorilla/mux"
)

// backupRestoreMax: how large a backup zip may be put back.
const backupRestoreMax = 512 << 20

func backupServerName() string {
	h, _ := os.Hostname()
	return h
}

func (s *Server) getBackup(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	m, err := mywant.BuildBackup(mywant.MyWantHomeDir(), backupServerName(), &buf)
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Backup failed", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="mywant-backup-`+time.Now().Format("2006-01-02")+`.zip"`)
	w.Header().Set("X-Backup-Content-Hash", m.ContentHash)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) getBackupManifest(w http.ResponseWriter, r *http.Request) {
	m, _, err := mywant.BuildBackupManifest(mywant.MyWantHomeDir(), backupServerName())
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Backup failed", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, m)
}

func (s *Server) getBackupThingArt(w http.ResponseWriter, r *http.Request) {
	rel := filepath.Clean(mux.Vars(r)["path"])
	if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		s.JSONError(w, r, http.StatusBadRequest, "Bad path", "")
		return
	}
	http.ServeFile(w, r, filepath.Join(mywant.MyWantHomeDir(), mywant.BackupThingArtDir, rel))
}

func (s *Server) postBackupRestore(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, backupRestoreMax+1))
	if err != nil || len(data) > backupRestoreMax {
		s.JSONError(w, r, http.StatusRequestEntityTooLarge, "Not read", "a backup zip of at most 512MB")
		return
	}
	dry := r.URL.Query().Get("dry_run") != ""
	rep, err := mywant.RestoreBackup(mywant.MyWantHomeDir(), data, dry)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Not a backup", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, rep)
}
