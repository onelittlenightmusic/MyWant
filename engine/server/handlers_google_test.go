package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mywant/engine/types"
)

// The server's one Google token is lent to a want's script only for the
// scopes its type declares; with none on file, the person is sent to the
// consent screen — asking for the declared scopes with the built-in ones.
func TestWantGoogleToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no Google token on file
	t.Setenv("GOOGLE_CLIENT_ID", "cid")
	t.Setenv("GOOGLE_CLIENT_SECRET", "csecret")
	s := patchTestServer(t)
	w := inquiryTestWant(t, s, "mail-test", nil, nil)
	def := s.wantTypeLoader.GetDefinition("queue")
	saved := def.Metadata.Labels
	t.Cleanup(func() { def.Metadata.Labels = saved })
	def.Metadata.Labels = map[string]string{GoogleScopesLabel: "https://www.googleapis.com/auth/gmail.modify"}
	types.GoogleDeclaredScopes = s.declaredGoogleScopes
	t.Cleanup(func() { types.GoogleDeclaredScopes = nil })

	path := "/api/v1/wants/" + w.Metadata.ID + "/google/token"
	if rec := patchTestDo(t, s, "POST", path, map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("no scope: %d %s", rec.Code, rec.Body.String())
	}
	if rec := patchTestDo(t, s, "POST", path, map[string]any{"scope": "https://www.googleapis.com/auth/drive"}); rec.Code != http.StatusForbidden {
		t.Fatalf("a scope its type does not declare: %d %s", rec.Code, rec.Body.String())
	}
	rec := patchTestDo(t, s, "POST", path, map[string]any{"scope": "https://www.googleapis.com/auth/gmail.modify", "purpose": "Gmail"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "accounts.google.com") {
		t.Fatalf("no token: %d %s", rec.Code, rec.Body.String())
	}
	url := rec.Body.String()
	if !strings.Contains(url, "gmail.modify") || !strings.Contains(url, "drive.file") {
		t.Fatalf("consent asks for the declared and the built-in scopes: %s", url)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".mywant", "secrets", "google.json")); err == nil {
		t.Fatal("a token kept without consent")
	}
}
