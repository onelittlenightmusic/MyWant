package types

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	. "mywant/engine/core"
)

func TestGoogleRefreshTokenMigratesFromBackup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	if err := SaveSecretField("backup_google", "want-1", "refresh_token", "old-tok"); err != nil {
		t.Fatal(err)
	}
	if got := loadGoogleRefreshToken("want-1"); got != "old-tok" {
		t.Fatalf("first load = %q", got)
	}
	// Moved, not copied: the per-want entry is gone and the shared one answers
	// for any want, including one that never had a token of its own.
	if left := LoadSecretField("backup_google", "want-1", "refresh_token"); left != "" {
		t.Fatalf("per-want token left behind: %q", left)
	}
	if got := loadGoogleRefreshToken("want-2"); got != "old-tok" {
		t.Fatalf("other want sees %q", got)
	}

	clearGoogleRefreshToken()
	if got := loadGoogleRefreshToken("want-2"); got != "" {
		t.Fatalf("after clear = %q", got)
	}
}

// A service the server signs in to, its token endpoint faked: the code the
// consent screen sent back is exchanged once, the access token lent again
// until it runs out, a refresh token handed back in place of the old kept,
// and a revoked one dropped — the person asked to sign in again, with the
// service's reason.
func TestOAuthProviderLendsAndRenews(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("X_CLIENT_ID", "cid")
	t.Setenv("X_CLIENT_SECRET", "csecret")

	var calls []url.Values
	revoked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, secret, ok := r.BasicAuth(); !ok || id != "cid" || secret != "csecret" {
			t.Errorf("the app's keys not sent as Basic: %v %q %q", ok, id, secret)
		}
		_ = r.ParseForm()
		if r.PostForm.Get("client_secret") != "" {
			t.Error("the secret also in the form")
		}
		calls = append(calls, r.PostForm)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case revoked:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Refresh token revoked"}`))
		case r.PostForm.Get("grant_type") == "authorization_code":
			_, _ = w.Write([]byte(`{"access_token":"a1","refresh_token":"r1","expires_in":3600}`))
		default:
			_, _ = w.Write([]byte(`{"access_token":"a2","refresh_token":"r2","expires_in":3600}`))
		}
	}))
	defer srv.Close()
	p := OAuthProvider{Name: "x", Title: "X", AuthURL: "https://x.example/authorize", TokenURL: srv.URL,
		ClientIDEnv: "X_CLIENT_ID", ClientSecretEnv: "X_CLIENT_SECRET", BasicAuth: true}
	defer p.ForgetToken()
	w := &Want{Metadata: Metadata{ID: "w1", Name: "player", Type: "x"}}
	def := &WantTypeDefinition{}
	for _, f := range []string{"oauth_code", "auth_url", "authorized", "oauth_redirect_uri"} {
		def.State = append(def.State, StateDef{Name: f, Label: WantTypeStateLabelCurrent})
	}
	w.SetStateLabels(def)
	ctx := context.Background()
	scope := "play read"

	// Nothing on file: the person is sent to sign in, back to the engine.
	if _, err := p.Access(ctx, w, scope); !errors.Is(err, ErrOAuthConsent) {
		t.Fatalf("no token: %v", err)
	}
	u := GetCurrent(w, "auth_url", "")
	if !strings.Contains(u, "x.example/authorize") || !strings.Contains(u, "state=player") ||
		!strings.Contains(u, url.QueryEscape(OAuthRedirectURI())) {
		t.Fatalf("auth_url %q", u)
	}

	// Signed in: the code taken in once, its access token lent.
	w.SetCurrent("oauth_code", "the-code")
	if tok, err := p.Access(ctx, w, scope); err != nil || tok != "a2" {
		// exchanged (r1), then lent from it: refreshed once to a2
		t.Fatalf("after sign-in: %q %v", tok, err)
	}
	if GetCurrent(w, "oauth_code", "x") != "" || len(calls) != 2 || calls[0].Get("code") != "the-code" {
		t.Fatalf("code not taken in once: %v", calls)
	}
	if got := LoadSecretField("x", "shared", "refresh_token"); got != "r2" {
		t.Fatalf("the refresh token handed back not kept: %q", got)
	}
	// Asked again at once: lent the same, the service not asked.
	if tok, _ := p.Access(ctx, w, scope); tok != "a2" || len(calls) != 2 {
		t.Fatalf("not lent again: %q, %d calls", tok, len(calls))
	}

	// Revoked: dropped, and the person asked again with the reason.
	oauthAccessCache.Lock()
	oauthAccessCache.m["x "+scope] = oauthAccess{token: "a2", expiry: time.Now().Add(-time.Second)}
	oauthAccessCache.Unlock()
	revoked = true
	_, err := p.Access(ctx, w, scope)
	if !errors.Is(err, ErrOAuthConsent) || !strings.Contains(err.Error(), "Refresh token revoked") {
		t.Fatalf("revoked: %v", err)
	}
	if got := LoadSecretField("x", "shared", "refresh_token"); got != "" {
		t.Fatalf("a revoked token kept: %q", got)
	}
}

// The redirect a consent screen comes back to is made from the engine's public
// URL as it is now — not from what a want kept from an earlier consent. Fly's
// Spotify sign-in went back to 127.0.0.1: the want had kept the redirect from
// before MYWANT_PUBLIC_URL was set, and read it before the public URL. The one
// kept is still what a code is exchanged with: the one it was issued for.
func TestOAuthRedirectFromPublicURLNow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("X_CLIENT_ID", "cid")
	t.Setenv("X_CLIENT_SECRET", "csecret")
	defer SetPublicURL("", 0)
	p := OAuthProvider{Name: "x", Title: "X", AuthURL: "https://x.example/authorize", ClientIDEnv: "X_CLIENT_ID", ClientSecretEnv: "X_CLIENT_SECRET"}
	w := &Want{Metadata: Metadata{ID: "w1", Name: "player", Type: "x"}}
	def := &WantTypeDefinition{}
	for _, f := range []string{"oauth_code", "auth_url", "authorized", "oauth_redirect_uri"} {
		def.State = append(def.State, StateDef{Name: f, Label: WantTypeStateLabelCurrent})
	}
	w.SetWantTypeDefinition(def)
	redirectOf := func(u string) string {
		pu, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		return pu.Query().Get("redirect_uri")
	}

	SetPublicURL("", 8080)
	_ = p.AskConsent(w, "s", "")
	if got := GetCurrent(w, "oauth_redirect_uri", ""); got != "http://127.0.0.1:8080/api/v1/oauth/callback" {
		t.Fatalf("kept before the public URL = %q", got)
	}

	// The public URL set (fly): the next consent comes back there.
	SetPublicURL("https://x.fly.dev", 8080)
	_ = p.AskConsent(w, "s", "")
	if got := redirectOf(GetCurrent(w, "auth_url", "")); got != "https://x.fly.dev/api/v1/oauth/callback" {
		t.Fatalf("consent comes back to %q, want the public URL", got)
	}
	if got := GetCurrent(w, "oauth_redirect_uri", ""); got != "https://x.fly.dev/api/v1/oauth/callback" {
		t.Fatalf("kept after = %q", got)
	}
	if got := p.consentRedirect(w); got != "https://x.fly.dev/api/v1/oauth/callback" {
		t.Fatalf("exchanged with %q", got)
	}
}
