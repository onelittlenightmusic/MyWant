package types

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	. "mywant/engine/core"
)

// One Google account per server, so one refresh token.
//
// Each Google-backed want used to keep its own token, keyed by its want id
// (backup_google / <want id>). That made every new Google want start from the
// consent screen even when the server was already authorized, and a token
// could not outlive the want it was stored under. The token belongs to the
// account the server talks to Google as, so it is kept once, under a shared
// key, and every Google want reads it from there.
//
// Scopes are additive: authorizing one want with include_granted_scopes keeps
// what the others were granted, so the one token grows to cover every Google
// type in use.
const (
	googleSecretNamespace = "google"
	googleSecretKey       = "shared"
	googleRefreshField    = "refresh_token"
)

// loadGoogleRefreshToken returns the server's Google refresh token, or "".
//
// A token that was stored per want before the token was shared is moved
// across the first time a want that owns one asks for it.
func loadGoogleRefreshToken(wantID string) string {
	if tok := LoadSecretField(googleSecretNamespace, googleSecretKey, googleRefreshField); tok != "" {
		return tok
	}
	legacy := LoadSecretField("backup_google", wantID, googleRefreshField)
	if legacy == "" {
		return ""
	}
	if err := saveGoogleRefreshToken(legacy); err != nil {
		return legacy
	}
	ClearSecret("backup_google", wantID)
	return legacy
}

func saveGoogleRefreshToken(tok string) error {
	return SaveSecretField(googleSecretNamespace, googleSecretKey, googleRefreshField, tok)
}

// clearGoogleRefreshToken drops the shared token — for a token Google no longer
// honours, which is dead for every want that uses it, not only the one that
// found out.
func clearGoogleRefreshToken() {
	ClearSecret(googleSecretNamespace, googleSecretKey)
}

// errGoogleConsent: the server holds no Google token that can do what was
// asked — none at all, or one not granted the scope — so the person has to
// be sent to Google's consent screen (the want's auth_url) first.
var errGoogleConsent = fmt.Errorf("google consent needed")

// googleDefaultRedirect is where Google sends the person back after consent
// when the want was not told otherwise (oauth_redirect_uri).
const googleDefaultRedirect = "http://localhost:8080/api/v1/oauth/callback"

// googleConsentURL is Google's consent screen for scope, coming back to the
// want named state with the code (handlers_oauth.go). Granted scopes are kept
// (include_granted_scopes), so the one shared token grows to cover every
// Google type in use.
func googleConsentURL(clientID, redirectURI, scope, state string) string {
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", scope)
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	q.Set("include_granted_scopes", "true")
	q.Set("state", state)
	return "https://accounts.google.com/o/oauth2/v2/auth?" + q.Encode()
}

// googleAccess is an access token for the want, from the server's shared
// refresh token — or, none on file, from the code the consent screen sent
// back (oauth_code). With neither, the want's auth_url is set to the consent
// screen for scope and errGoogleConsent returned: the want waits for the
// person, it has not failed. The want keeps google_client_id, oauth_code,
// oauth_redirect_uri, authorized and auth_url (current).
func googleAccess(ctx context.Context, want *Want, scope string) (string, error) {
	clientID := firstNonEmpty(GetCurrent(want, "google_client_id", ""), os.Getenv("GOOGLE_CLIENT_ID"))
	clientSecret := firstNonEmpty(GetCurrent(want, "google_client_secret", ""), os.Getenv("GOOGLE_CLIENT_SECRET"))
	if clientID == "" || clientSecret == "" {
		return "", fmt.Errorf("no Google client: set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET (mywant config env set)")
	}
	redirectURI := firstNonEmpty(GetCurrent(want, "oauth_redirect_uri", ""), googleDefaultRedirect)
	consent := func() (string, error) { return "", googleAskConsent(want, scope) }
	refreshToken := loadGoogleRefreshToken(want.Metadata.ID)
	if code := GetCurrent(want, "oauth_code", ""); code != "" {
		// A code just sent back: it carries the scope asked for now, so it
		// wins over a token on file that may not.
		rt, err := googleExchangeCode(ctx, clientID, clientSecret, code, redirectURI)
		want.SetCurrent("oauth_code", "") // one use, whatever came of it
		if err != nil {
			return "", fmt.Errorf("code exchange: %w", err)
		}
		if err := saveGoogleRefreshToken(rt); err != nil {
			return "", fmt.Errorf("save token: %w", err)
		}
		refreshToken = rt
	}
	if refreshToken == "" {
		return consent()
	}
	access, err := googleRefreshAccessToken(ctx, clientID, clientSecret, refreshToken)
	if err != nil {
		if strings.Contains(err.Error(), "invalid_grant") {
			clearGoogleRefreshToken()
			return consent()
		}
		return "", fmt.Errorf("token refresh: %w", err)
	}
	want.SetCurrent("authorized", true)
	want.SetCurrent("auth_url", "")
	return access, nil
}

// GoogleAccess is an access token for want's scope, from the server's one
// Google token, for a script of its type (server handlers_google.go); an
// error IsGoogleConsent when the person has to allow it first.
func GoogleAccess(ctx context.Context, want *Want, scope string) (string, error) {
	return googleAccess(ctx, want, scope)
}

// GoogleAskConsent sends the person to Google's consent screen for scope
// again (the want's auth_url): Google refused the token for want of it.
func GoogleAskConsent(want *Want, scope string) error { return googleAskConsent(want, scope) }

// GoogleConsentAsk asks the person to allow Google: a choice that opens the
// consent screen (url) on the screen it is chosen on, and あとで. Allowed, the
// screen comes back to the server's callback, which runs the want again — so
// nothing is said after it ("allowed" pressed by hand asked it again unallowed).
func GoogleConsentAsk(why, url string) Proposal {
	return Proposal{
		ID:      "consent",
		Ask:     why + "「Google で許可する」で、許可の画面を開きます。",
		Choices: []ProposalChoice{{Label: "Google で許可する", Open: url}, {Label: "あとで"}},
	}
}

// IsGoogleConsent: err is the person having to allow Google first.
func IsGoogleConsent(err error) bool { return errors.Is(err, errGoogleConsent) }

// googleScopes are the scopes every Google type of this server uses. The
// consent screen asks for all of them at once, whichever want sends the
// person there, so one consent covers them all — the one shared token is
// then good for the Drive backup and the calendar alike.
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

// googleAskConsent sets the want's auth_url to Google's consent screen for
// scope — the token on file, if any, cannot do what was asked — and returns
// errGoogleConsent.
func googleAskConsent(want *Want, scope string) error {
	redirectURI := firstNonEmpty(GetCurrent(want, "oauth_redirect_uri", ""), googleDefaultRedirect)
	want.SetCurrent("authorized", false)
	want.SetCurrent("auth_url", GoogleConsentURL(want, scope))
	if GetCurrent(want, "oauth_redirect_uri", "") == "" {
		want.SetCurrent("oauth_redirect_uri", redirectURI)
	}
	return errGoogleConsent
}

// GoogleConsentURL is Google's consent screen for scope (with every other
// the server uses), coming back to want.
func GoogleConsentURL(want *Want, scope string) string {
	clientID := firstNonEmpty(GetCurrent(want, "google_client_id", ""), os.Getenv("GOOGLE_CLIENT_ID"))
	redirectURI := firstNonEmpty(GetCurrent(want, "oauth_redirect_uri", ""), googleDefaultRedirect)
	return googleConsentURL(clientID, redirectURI, googleConsentScopes(scope), want.Metadata.Name)
}

// googleNeedsScope: Google refused for want of a scope the token was not
// granted — the person is asked again, for it.
func googleNeedsScope(status int, body string) bool {
	return status == 403 && (strings.Contains(body, "insufficient") || strings.Contains(body, "ACCESS_TOKEN_SCOPE_INSUFFICIENT"))
}
