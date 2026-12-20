package types

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "mywant/engine/core"
)

// agent_backup_google — a `do` agent that dumps every deployed want's state to
// a single JSON file on Google Drive, overwriting it in place each run.
//
// Wire it up with `spec.when: [{ every: "10 minutes" }]` on the want: the
// scheduler restarts the want on that interval, the want re-reaches, and this
// runs again.
//
// Auth follows the same OAuth path as the Spotify / Gmail types (see
// handlers_oauth.go): give the want google_client_id / google_client_secret,
// send the user to Google's consent screen with state=<want name> and
// redirect_uri=<host>/api/v1/oauth/callback, and the callback stores the code
// as `oauth_code`. The first run exchanges that code for a refresh token and
// keeps it in ~/.mywant/secrets as the server's shared Google token (see
// google_token.go); every run after refreshes an access token from it. A
// server that already holds that token is authorized without the consent step.
const backupGoogleAgentName = "agent_backup_google"

func init() {
	RegisterWithInit(func() {
		RegisterDoAgent(backupGoogleAgentName, executeBackupToGoogle)
	})
}

const (
	googleTokenURL = "https://oauth2.googleapis.com/token"
	driveUploadURL = "https://www.googleapis.com/upload/drive/v3/files"
	driveFilesURL  = "https://www.googleapis.com/drive/v3/files"
)

func executeBackupToGoogle(ctx context.Context, want *Want) error {
	clientID := firstNonEmpty(GetCurrent(want, "google_client_id", ""), os.Getenv("GOOGLE_CLIENT_ID"))
	clientSecret := firstNonEmpty(GetCurrent(want, "google_client_secret", ""), os.Getenv("GOOGLE_CLIENT_SECRET"))
	if clientID == "" || clientSecret == "" {
		want.SetCurrent("backup_status", "waiting_auth")
		want.StoreLog("[BACKUP-GOOGLE] missing google_client_id / google_client_secret")
		return nil
	}
	// Publish the client id into state (it is not a secret — it rides in the
	// consent redirect anyway) so the card can build the "Authorize" link even
	// when the id only ever came from an env var.
	if GetCurrent(want, "google_client_id", "") != clientID {
		want.SetCurrent("google_client_id", clientID)
	}

	// The refresh token lives in ~/.mywant/secrets, not in want state — so it
	// stays out of state.yaml and out of the snapshot this very agent writes to
	// Drive. It is the server's one Google token, shared with every other
	// Google want (see google_token.go).
	refreshToken := loadGoogleRefreshToken(want.Metadata.ID)
	// One-time migration: a want authorized before the token moved out of state.
	if refreshToken == "" {
		if legacy := GetCurrent(want, "google_refresh_token", ""); legacy != "" {
			if err := saveGoogleRefreshToken(legacy); err == nil {
				want.SetCurrent("google_refresh_token", "")
				refreshToken = legacy
				want.StoreLog("[BACKUP-GOOGLE] migrated refresh token from state to ~/.mywant/secrets")
			}
		}
	}
	if refreshToken == "" {
		// First run: turn the code the OAuth callback captured into a refresh
		// token. If it is not here yet the user has not authorized — wait,
		// don't fail.
		code := GetCurrent(want, "oauth_code", "")
		if code == "" {
			want.SetCurrent("authorized", false)
			want.SetCurrent("backup_status", "waiting_auth")
			want.StoreLog("[BACKUP-GOOGLE] no refresh token yet — authorize with Google (state=%s)", want.Metadata.Name)
			return nil
		}
		redirectURI := firstNonEmpty(GetCurrent(want, "oauth_redirect_uri", ""), "http://localhost:8080/api/v1/oauth/callback")
		rt, err := googleExchangeCode(ctx, clientID, clientSecret, code, redirectURI)
		if err != nil {
			return backupGoogleFail(want, "code exchange", err)
		}
		if err := saveGoogleRefreshToken(rt); err != nil {
			return backupGoogleFail(want, "save token", err)
		}
		refreshToken = rt
		want.SetCurrent("oauth_code", "") // consumed
		want.SetCurrent("authorized", true)
		want.StoreLog("[BACKUP-GOOGLE] obtained refresh token (stored in ~/.mywant/secrets)")
	} else {
		want.SetCurrent("authorized", true)
	}

	accessToken, err := googleRefreshAccessToken(ctx, clientID, clientSecret, refreshToken)
	if err != nil {
		// A revoked or expired refresh token (test-mode tokens lapse after a
		// week) can only be fixed by authorizing again — drop it so the card
		// goes back to "authorize" rather than failing forever.
		if strings.Contains(err.Error(), "invalid_grant") {
			clearGoogleRefreshToken()
			want.SetCurrent("authorized", false)
		}
		return backupGoogleFail(want, "token refresh", err)
	}

	// The server's backup (core/backup.go): sent when its content changed,
	// a zip a day, kept backupKeepDays; the pictures of things one at a time,
	// when added or changed.
	return backupToDrive(ctx, want, accessToken)
}

// backupKeepDays: how many days' zips are kept on Drive.
const backupKeepDays = 7

func backupToDrive(ctx context.Context, want *Want, accessToken string) error {
	home := MyWantHomeDir()
	host, _ := os.Hostname()
	m, _, err := BuildBackupManifest(home, host)
	if err != nil {
		return backupGoogleFail(want, "backup", err)
	}
	fileName := firstNonEmpty(GetCurrent(want, "drive_file_name", ""), defaultBackupFileName())
	if GetCurrent(want, "drive_file_name", "") != fileName {
		want.SetCurrent("drive_file_name", fileName)
	}
	base := strings.TrimSuffix(fileName, ".json")
	folderID := GetCurrent(want, "drive_folder_id", "")
	now := time.Now()
	day := now.Format("2006-01-02")
	days := map[string]any{}
	for k, v := range GetCurrent(want, "backup_day_files", map[string]any{}) {
		days[k] = v
	}

	sent := 0
	if m.ContentHash != GetCurrent(want, "backup_content_hash", "") || days[day] == nil {
		var buf bytes.Buffer
		if _, err := BuildBackup(home, host, &buf); err != nil {
			return backupGoogleFail(want, "backup", err)
		}
		prev, _ := days[day].(string)
		id, err := driveUpsert(ctx, accessToken, prev, base+"-"+day+".zip", folderID, buf.Bytes(), "application/zip")
		if err != nil {
			return backupGoogleFail(want, "drive upload", err)
		}
		days[day] = id
		sent = buf.Len()
		want.SetCurrent("backup_content_hash", m.ContentHash)
		want.SetCurrent("backup_bytes", sent)
		// The days past keeping, let go.
		cutoff := now.AddDate(0, 0, -backupKeepDays).Format("2006-01-02")
		for d, v := range days {
			if d <= cutoff {
				if id, _ := v.(string); id != "" {
					if err := driveDelete(ctx, accessToken, id); err != nil {
						want.StoreLog("[BACKUP-GOOGLE] could not delete %s's backup: %v", d, err)
					}
				}
				delete(days, d)
			}
		}
		want.SetCurrent("backup_day_files", days)
	}

	art, err := backupThingArtToDrive(ctx, want, accessToken, home, base, folderID, m.ThingArt)
	if err != nil {
		return backupGoogleFail(want, "thing art upload", err)
	}
	want.SetCurrent("last_backup_at", now.Format(time.RFC3339))
	want.SetCurrent("error", "")
	want.SetCurrent("backup_status", "done")
	if sent == 0 && art == 0 {
		want.StoreLog("[BACKUP-GOOGLE] nothing changed since the last backup")
	} else {
		want.StoreLog("[BACKUP-GOOGLE] sent %s-%s.zip (%d bytes) and %d pictures of things", base, day, sent, art)
	}
	return nil
}

// backupThingArtToDrive sends the pictures of things added or changed since
// they were last sent (by their hashes) to a folder of their own; how many.
func backupThingArtToDrive(ctx context.Context, want *Want, accessToken, home, base, folderID string, art []BackupEntry) (int, error) {
	sentArt := map[string]any{}
	for k, v := range GetCurrent(want, "thing_art_files", map[string]any{}) {
		sentArt[k] = v
	}
	var todo []BackupEntry
	for _, e := range art {
		was, _ := sentArt[e.Path].(map[string]any)
		if was == nil || was["sha256"] != e.SHA256 {
			todo = append(todo, e)
		}
	}
	if len(todo) == 0 {
		return 0, nil
	}
	folder := GetCurrent(want, "thing_art_folder_id", "")
	if folder == "" {
		id, err := driveCreateFolder(ctx, accessToken, base+"-thing-art", folderID)
		if err != nil {
			return 0, err
		}
		folder = id
		want.SetCurrent("thing_art_folder_id", folder)
	}
	n := 0
	for _, e := range todo {
		data, err := os.ReadFile(filepath.Join(home, BackupThingArtDir, filepath.FromSlash(e.Path)))
		if err != nil {
			continue
		}
		was, _ := sentArt[e.Path].(map[string]any)
		prev, _ := was["id"].(string)
		kind := mime.TypeByExtension(filepath.Ext(e.Path))
		if kind == "" {
			kind = "application/octet-stream"
		}
		id, err := driveUpsert(ctx, accessToken, prev, strings.ReplaceAll(e.Path, "/", "_"), folder, data, kind)
		if err != nil {
			want.SetCurrent("thing_art_files", sentArt) // what was sent stays sent
			return n, err
		}
		sentArt[e.Path] = map[string]any{"sha256": e.SHA256, "id": id}
		n++
	}
	want.SetCurrent("thing_art_files", sentArt)
	return n, nil
}

func backupGoogleFail(want *Want, stage string, err error) error {
	msg := fmt.Sprintf("%s: %v", stage, err)
	want.SetCurrent("backup_status", "failed")
	want.SetCurrent("error", msg)
	want.StoreLog("[BACKUP-GOOGLE] %s", msg)
	// Told as its failed timing, to whoever hears it (a Slack notifier).
	want.TellFailure(msg)
	// Swallowed: a failed run should not wedge the want. The next `when` tick
	// tries again, and `error` / `backup_status` say what happened.
	return nil
}

// ── Google OAuth ────────────────────────────────────────────────────────────

type googleTokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func googleExchangeCode(ctx context.Context, clientID, clientSecret, code, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("redirect_uri", redirectURI)
	tr, err := googlePostToken(ctx, form)
	if err != nil {
		return "", err
	}
	if tr.RefreshToken == "" {
		return "", fmt.Errorf("no refresh_token in response (was access_type=offline & prompt=consent set on the auth URL?)")
	}
	return tr.RefreshToken, nil
}

func googleRefreshAccessToken(ctx context.Context, clientID, clientSecret, refreshToken string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	tr, err := googlePostToken(ctx, form)
	if err != nil {
		return "", err
	}
	if tr.AccessToken == "" {
		return "", fmt.Errorf("no access_token in refresh response")
	}
	return tr.AccessToken, nil
}

func googlePostToken(ctx context.Context, form url.Values) (*googleTokenResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var tr googleTokenResp
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, fmt.Errorf("parse token response (HTTP %d): %s", resp.StatusCode, truncate(string(body), 200))
	}
	if tr.Error != "" {
		return nil, fmt.Errorf("%s: %s", tr.Error, tr.ErrorDesc)
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("token endpoint HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	return &tr, nil
}

// ── Google Drive ───────────────────────────────────────────────────────────

// driveUpsertJSON overwrites the file at fileID with body (uploadType=media,
// PATCH). With no fileID it creates one (multipart: metadata + media) and
// returns the new id.
func driveUpsertJSON(ctx context.Context, accessToken, fileID, fileName, folderID string, body []byte) (string, error) {
	return driveUpsert(ctx, accessToken, fileID, fileName, folderID, body, "application/json")
}

// driveUpsert writes body (of kind contentType) to the Drive file fileID, or
// a new one named fileName in folderID; the file's id.
func driveUpsert(ctx context.Context, accessToken, fileID, fileName, folderID string, body []byte, contentType string) (string, error) {
	if fileID != "" {
		u := fmt.Sprintf("%s/%s?uploadType=media", driveUploadURL, url.PathEscape(fileID))
		req, err := http.NewRequestWithContext(ctx, http.MethodPatch, u, bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Content-Type", contentType)
		id, err := driveDo(req, fileID)
		if err == nil {
			return id, nil
		}
		// The stored id may be stale (file trashed / deleted) — fall through
		// and make a fresh one rather than failing every run forever.
		if !strings.Contains(err.Error(), "404") {
			return "", err
		}
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	meta := map[string]any{"name": fileName, "mimeType": contentType}
	if folderID != "" {
		meta["parents"] = []string{folderID}
	}
	metaJSON, _ := json.Marshal(meta)
	mh := make(textproto.MIMEHeader)
	mh.Set("Content-Type", "application/json; charset=UTF-8")
	pw, _ := mw.CreatePart(mh)
	pw.Write(metaJSON)

	mh2 := make(textproto.MIMEHeader)
	mh2.Set("Content-Type", contentType)
	pw2, _ := mw.CreatePart(mh2)
	pw2.Write(body)
	mw.Close()

	u := driveUploadURL + "?uploadType=multipart&fields=id"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "multipart/related; boundary="+mw.Boundary())
	return driveDo(req, "")
}

// driveDelete deletes a Drive file (one this app made: drive.file).
func driveDelete(ctx context.Context, accessToken, fileID string) error {
	u := fmt.Sprintf("%s/%s", driveFilesURL, url.PathEscape(fileID))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("drive delete: HTTP %d: %s", resp.StatusCode, truncate(string(b), 200))
	}
	return nil
}

// driveCreateFolder makes a Drive folder named name in parent (My Drive's
// root when empty); its id.
func driveCreateFolder(ctx context.Context, accessToken, name, parent string) (string, error) {
	meta := map[string]any{"name": name, "mimeType": "application/vnd.google-apps.folder"}
	if parent != "" {
		meta["parents"] = []string{parent}
	}
	body, _ := json.Marshal(meta)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, driveFilesURL+"?fields=id", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	return driveDo(req, "")
}

// driveRenameFile changes just the name metadata on an existing Drive file.
func driveRenameFile(ctx context.Context, accessToken, fileID, name string) error {
	body, _ := json.Marshal(map[string]any{"name": name})
	u := fmt.Sprintf("%s/%s?fields=id", driveFilesURL, url.PathEscape(fileID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	_, err = driveDo(req, fileID)
	return err
}

func driveDo(req *http.Request, fallbackID string) (string, error) {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("drive HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &out)
	if out.ID != "" {
		return out.ID, nil
	}
	return fallbackID, nil
}

// ── small helpers ──────────────────────────────────────────────────────────

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// defaultBackupFileName is "mywant-backup-<server>.json", where <server> is
// MYWANT_SERVER_ID if set (a Fly machine, say, can give itself a clean name)
// and otherwise the sanitised hostname.
func defaultBackupFileName() string {
	id := strings.TrimSpace(os.Getenv("MYWANT_SERVER_ID"))
	if id == "" {
		if h, err := os.Hostname(); err == nil {
			id = h
		}
	}
	id = sanitiseFileToken(id)
	if id == "" {
		return "mywant-backup.json"
	}
	return "mywant-backup-" + id + ".json"
}

func sanitiseFileToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-.")
}
