package types

import (
	"context"
	"errors"
	"strings"

	. "mywant/engine/core"
)

// The services the server signs in to (oauth_token.go). A custom type's
// script asks for a token of one with POST /api/v1/wants/{id}/oauth/<name>/token,
// for the scopes its type declares (label <name>-scopes).
var oauthProviders = map[string]OAuthProvider{
	"google":  googleOAuth,
	"spotify": spotifyOAuth,
}

// ── Google ──────────────────────────────────────────────────────────────────
//
// The Drive backup, the calendar and custom types (Gmail) share one Google
// token. Scopes are additive: the consent screen asks for every scope the
// server uses (include_granted_scopes keeps what was granted before), so the
// one token covers every Google type in use.

var googleOAuth = OAuthProvider{
	Name:              "google",
	Title:             "Google",
	AuthURL:           "https://accounts.google.com/o/oauth2/v2/auth",
	TokenURL:          "https://oauth2.googleapis.com/token",
	ClientIDEnv:       "GOOGLE_CLIENT_ID",
	ClientSecretEnv:   "GOOGLE_CLIENT_SECRET",
	ClientIDField:     "google_client_id",
	ClientSecretField: "google_client_secret",
	// The Redirect URI the Google app was registered with.
	DefaultRedirect: "http://localhost:8080/api/v1/oauth/callback",
	AuthParams: map[string]string{
		"access_type":            "offline", // a refresh token
		"prompt":                 "consent", // ... every time, not only the first
		"include_granted_scopes": "true",
	},
	ConsentScopes: googleConsentScopes,
	// Before it was shared, the token was kept per want.
	LegacyRefresh: func(wantID string) (string, func()) {
		return LoadSecretField("backup_google", wantID, "refresh_token"),
			func() { ClearSecret("backup_google", wantID) }
	},
	AskOnBoard: true,
}

// errGoogleConsent is ErrOAuthConsent, by the name the Google agents test.
var errGoogleConsent = ErrOAuthConsent

func loadGoogleRefreshToken(wantID string) string { return googleOAuth.RefreshToken(wantID) }
func saveGoogleRefreshToken(tok string) error     { return googleOAuth.SaveRefreshToken(tok) }
func clearGoogleRefreshToken()                    { googleOAuth.ForgetToken() }

func googleAccess(ctx context.Context, want *Want, scope string) (string, error) {
	return googleOAuth.Access(ctx, want, scope)
}

func googleAskConsent(want *Want, scope string) error {
	return googleOAuth.AskConsent(want, scope, "")
}

// GoogleConsentURL is Google's consent screen for scope (with every other
// the server uses), coming back to want.
func GoogleConsentURL(want *Want, scope string) string { return googleOAuth.ConsentURL(want, scope) }

// GoogleConsentAsk asks the person to allow Google (OAuthConsentAsk).
func GoogleConsentAsk(why, url string) Proposal { return googleOAuth.OAuthConsentAsk(why, url) }

// IsGoogleConsent: err is the person having to allow Google first.
func IsGoogleConsent(err error) bool { return errors.Is(err, ErrOAuthConsent) }

// googleScopes are the scopes the built-in Google types use.
var googleScopes = []string{
	"https://www.googleapis.com/auth/drive.file",
	"https://www.googleapis.com/auth/calendar.events",
}

// GoogleDeclaredScopes are the scopes the custom types loaded now declare
// (their label google-scopes; set by the server): asked for with the
// built-in ones, so one consent covers a Google type that is not built in.
var GoogleDeclaredScopes func() []string

// googleConsentScopes is scope with every other the server uses.
func googleConsentScopes(scope string) string {
	all := append([]string{}, googleScopes...)
	extra := strings.Fields(scope)
	if GoogleDeclaredScopes != nil {
		extra = append(GoogleDeclaredScopes(), extra...)
	}
	for _, s := range extra {
		known := false
		for _, a := range all {
			known = known || a == s
		}
		if !known {
			all = append(all, s)
		}
	}
	return strings.Join(all, " ")
}

// googleNeedsScope: Google refused for want of a scope the token was not
// granted — the person is asked again, for it.
func googleNeedsScope(status int, body string) bool {
	return status == 403 && (strings.Contains(body, "insufficient") || strings.Contains(body, "ACCESS_TOKEN_SCOPE_INSUFFICIENT"))
}

// ── Spotify ─────────────────────────────────────────────────────────────────
//
// The spotify custom type's script plays and reads what is playing with a
// token lent from here. Spotify refuses a localhost Redirect URI, so it comes
// back to the engine's public URL (http://127.0.0.1:8080 unless public_url
// says otherwise). The type tells the person itself when it is not signed in
// (a capability's tell), so the server does not ask as well.

var spotifyOAuth = OAuthProvider{
	Name:            "spotify",
	Title:           "Spotify",
	AuthURL:         "https://accounts.spotify.com/authorize",
	TokenURL:        "https://accounts.spotify.com/api/token",
	ClientIDEnv:     "SPOTIFY_CLIENT_ID",
	ClientSecretEnv: "SPOTIFY_CLIENT_SECRET",
	BasicAuth:       true,
}
