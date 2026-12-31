package types

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	. "mywant/engine/core"
)

// The server signs in to a service once, and lends short-lived access tokens
// of it — to its own agents (the Drive backup, the calendar) and to a custom
// type's script (POST /api/v1/wants/{id}/oauth/{provider}/token, server
// handlers_oauth_token.go). The app's client secret and the refresh token
// stay with the engine: never in want state, never in a plugin's container.
//
// One account per service and server, so one refresh token, kept under the
// provider's name in ~/.mywant/secrets (<provider>/shared). It used to be
// kept per want (backup_google / <want id>), which made every new want start
// from the consent screen and lost the token with the want.
//
// The person signs in in their own browser; the provider sends it back to
// the engine's /api/v1/oauth/callback with the want's name as state
// (handlers_oauth.go), which puts the code on the want as oauth_code and
// runs it again; the next Access takes the code in.
//
// What differs between services is an OAuthProvider (oauth_providers.go).

// OAuthProvider is a service the server signs in to and lends tokens of.
type OAuthProvider struct {
	Name            string // the secrets' namespace and the path's: "google"
	Title           string // in what is said: "Google"
	AuthURL         string // the consent screen
	TokenURL        string
	ClientIDEnv     string // the config environments holding the app's keys
	ClientSecretEnv string
	// ClientIDField, ClientSecretField: want-state fields that may name the
	// app instead (google_client_id), for wants made before the environments.
	ClientIDField, ClientSecretField string
	// DefaultRedirect is where the consent screen comes back to; empty: the
	// engine's callback at its public URL as it is now (OAuthRedirectURI). It
	// must be a Redirect URI registered for the app.
	DefaultRedirect string
	// AuthParams are put on the consent screen's URL besides the usual.
	AuthParams map[string]string
	// BasicAuth: the app's keys go to the token endpoint as HTTP Basic, not
	// in the form.
	BasicAuth bool
	// ConsentScopes is what the consent screen asks for when scope is wanted
	// (more, so one consent covers every want of the server); nil: scope.
	ConsentScopes func(scope string) string
	// LegacyRefresh finds a refresh token kept where it was before it was
	// shared (want is the one asking), to be moved across; nil: none.
	LegacyRefresh func(wantID string) (token string, clear func())
	// AskOnBoard: a script refused for want of a sign-in has the person asked
	// on the board by the server (OAuthConsentAsk). Off for a type that
	// tells of it itself (a capability's tell), so it is not asked twice.
	AskOnBoard bool
}

// ErrOAuthConsent: the server holds no token of the provider that can do
// what was asked — none at all, one taken back, one not granted the scope —
// so the person has to be sent to the consent screen (the want's auth_url)
// first. The want waits for the person; it has not failed.
var ErrOAuthConsent = errors.New("sign-in needed")

// OAuthRedirectURI is the engine's callback at its public URL — the address
// the person's browser reaches it by (core/public_url.go).
func OAuthRedirectURI() string {
	base := PublicURL()
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	return base + "/api/v1/oauth/callback"
}

func (p OAuthProvider) client(want *Want) (id, secret string) {
	if p.ClientIDField != "" {
		id = GetCurrent(want, p.ClientIDField, "")
	}
	if p.ClientSecretField != "" {
		secret = GetCurrent(want, p.ClientSecretField, "")
	}
	return firstNonEmpty(id, os.Getenv(p.ClientIDEnv)), firstNonEmpty(secret, os.Getenv(p.ClientSecretEnv))
}

// ClientID is the app's id for want (not a secret: it rides in the consent
// screen's URL anyway).
func (p OAuthProvider) ClientID(want *Want) string {
	id, _ := p.client(want)
	return id
}

// redirect is where a consent screen asked for now comes back to: made each
// time from the engine's public URL as it is now. What a want kept from an
// earlier consent (oauth_redirect_uri) is not read for it — kept from before
// the public URL was set, it sent fly's sign-in back to 127.0.0.1.
func (p OAuthProvider) redirect() string {
	return firstNonEmpty(p.DefaultRedirect, OAuthRedirectURI())
}

// consentRedirect is the one the consent screen that sent want its code was
// asked with (kept by AskConsent): a code is exchanged with the redirect it
// was issued for.
func (p OAuthProvider) consentRedirect(want *Want) string {
	return firstNonEmpty(GetCurrent(want, "oauth_redirect_uri", ""), p.redirect())
}

// RefreshToken is the server's refresh token of the provider, or "" — one
// kept where it was before it was shared moved across first.
func (p OAuthProvider) RefreshToken(wantID string) string {
	if tok := LoadSecretField(p.Name, "shared", "refresh_token"); tok != "" {
		return tok
	}
	if p.LegacyRefresh == nil {
		return ""
	}
	legacy, clear := p.LegacyRefresh(wantID)
	if legacy == "" {
		return ""
	}
	if err := p.SaveRefreshToken(legacy); err != nil {
		return legacy
	}
	if clear != nil {
		clear()
	}
	return legacy
}

// SaveRefreshToken keeps tok as the server's refresh token of the provider.
func (p OAuthProvider) SaveRefreshToken(tok string) error {
	return SaveSecretField(p.Name, "shared", "refresh_token", tok)
}

// ForgetToken drops the refresh token — one the provider no longer honours
// is dead for every want that uses it, not only the one that found out —
// and the access token lent from it.
func (p OAuthProvider) ForgetToken() {
	ClearSecret(p.Name, "shared")
	oauthAccessCache.Lock()
	for k := range oauthAccessCache.m {
		if strings.HasPrefix(k, p.Name+" ") {
			delete(oauthAccessCache.m, k)
		}
	}
	oauthAccessCache.Unlock()
}

// DropAccess forgets the access token lent for scope: the service refused it
// (a 401), so the next Access refreshes rather than lends it again.
func (p OAuthProvider) DropAccess(scope string) {
	oauthAccessCache.Lock()
	delete(oauthAccessCache.m, p.Name+" "+scope)
	oauthAccessCache.Unlock()
}

// ConsentURL is the provider's consent screen for scope, coming back to want
// with the code.
func (p OAuthProvider) ConsentURL(want *Want, scope string) string {
	if p.ConsentScopes != nil {
		scope = p.ConsentScopes(scope)
	}
	q := url.Values{}
	q.Set("client_id", p.ClientID(want))
	q.Set("redirect_uri", p.redirect())
	q.Set("response_type", "code")
	q.Set("scope", scope)
	for k, v := range p.AuthParams {
		q.Set(k, v)
	}
	q.Set("state", want.Metadata.Name)
	return p.AuthURL + "?" + q.Encode()
}

// AskConsent sets the want's auth_url to the consent screen for scope — the
// token on file, if any, cannot do what was asked — and returns
// ErrOAuthConsent, with why when the provider said.
func (p OAuthProvider) AskConsent(want *Want, scope, why string) error {
	want.SetCurrent("authorized", false)
	want.SetCurrent("auth_url", p.ConsentURL(want, scope))
	// The one this consent was asked with, each time: its code is exchanged
	// with it (consentRedirect).
	want.SetCurrent("oauth_redirect_uri", p.redirect())
	if why != "" {
		return fmt.Errorf("%w: %s", ErrOAuthConsent, why)
	}
	return ErrOAuthConsent
}

// The access token last lent, a provider and scope each: a script that polls
// asks every few seconds, and is lent the same token until it is about to
// run out rather than have it refreshed at the provider each time.
var oauthAccessCache = struct {
	sync.Mutex
	m map[string]oauthAccess
}{m: map[string]oauthAccess{}}

type oauthAccess struct {
	token  string
	expiry time.Time
}

// Access is an access token for want's scope, from the server's refresh
// token — or, none on file, from the code the consent screen sent back
// (oauth_code). With neither, the want's auth_url is set to the consent
// screen for scope and ErrOAuthConsent returned. The want keeps oauth_code,
// oauth_redirect_uri (the redirect its last consent was asked with),
// authorized and auth_url (current).
func (p OAuthProvider) Access(ctx context.Context, want *Want, scope string) (string, error) {
	id, secret := p.client(want)
	if id == "" || secret == "" {
		return "", fmt.Errorf("no %s app: set %s and %s (mywant config env set)", p.Title, p.ClientIDEnv, p.ClientSecretEnv)
	}
	key := p.Name + " " + scope
	refreshToken := p.RefreshToken(want.Metadata.ID)
	if code := GetCurrent(want, "oauth_code", ""); code != "" {
		// A code just sent back: it carries the scope asked for now, so it
		// wins over a token on file that may not.
		rt, err := p.ExchangeCode(ctx, id, secret, code, p.consentRedirect(want))
		want.SetCurrent("oauth_code", "") // one use, whatever came of it
		if err != nil {
			return "", fmt.Errorf("code exchange: %w", err)
		}
		if err := p.SaveRefreshToken(rt); err != nil {
			return "", fmt.Errorf("save token: %w", err)
		}
		refreshToken = rt
		oauthAccessCache.Lock()
		delete(oauthAccessCache.m, key)
		oauthAccessCache.Unlock()
	}
	if refreshToken == "" {
		return "", p.AskConsent(want, scope, "")
	}
	oauthAccessCache.Lock()
	a, ok := oauthAccessCache.m[key]
	oauthAccessCache.Unlock()
	if !ok || !time.Now().Before(a.expiry) {
		got, err := p.Refresh(ctx, id, secret, refreshToken)
		if err != nil {
			var te *OAuthTokenError
			if errors.As(err, &te) && te.Code == "invalid_grant" {
				// Revoked or run out (Google's test-mode tokens lapse
				// after a week): only a new sign-in mends it.
				p.ForgetToken()
				return "", p.AskConsent(want, scope, te.Reason())
			}
			return "", fmt.Errorf("token refresh: %w", err)
		}
		a = oauthAccess{token: got.AccessToken, expiry: got.expiry()}
		oauthAccessCache.Lock()
		oauthAccessCache.m[key] = a
		oauthAccessCache.Unlock()
	}
	want.SetCurrent("authorized", true)
	want.SetCurrent("auth_url", "")
	return a.token, nil
}

// OAuthTokens is the token endpoint's answer.
type OAuthTokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// expiry is a minute before the access token runs out.
func (t OAuthTokens) expiry() time.Time {
	life := time.Duration(t.ExpiresIn) * time.Second
	if life <= 0 {
		life = time.Hour
	}
	return time.Now().Add(life - time.Minute)
}

// OAuthTokenError is the token endpoint's refusal, with the reason it gave.
type OAuthTokenError struct {
	Status      int
	Code        string // error: invalid_grant, invalid_client, ...
	Description string // error_description: "Refresh token revoked", ...
}

func (e *OAuthTokenError) Error() string {
	s := fmt.Sprintf("HTTP %d", e.Status)
	if e.Code != "" {
		s += ": " + e.Code
	}
	if e.Description != "" {
		s += " (" + e.Description + ")"
	}
	return s
}

// Reason is what the provider said, in its words.
func (e *OAuthTokenError) Reason() string {
	return firstNonEmpty(e.Description, e.Code, http.StatusText(e.Status))
}

// ExchangeCode turns the code the consent screen sent back into a refresh
// token.
func (p OAuthProvider) ExchangeCode(ctx context.Context, id, secret, code, redirectURI string) (string, error) {
	got, err := p.postToken(ctx, id, secret, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {redirectURI},
	})
	if err != nil {
		return "", err
	}
	if got.RefreshToken == "" {
		return "", fmt.Errorf("no refresh_token in response (does the consent screen ask for offline access?)")
	}
	return got.RefreshToken, nil
}

// Refresh is a new access token from the refresh token. A new refresh token
// handed back in place of the old (the old then stops working) is kept.
func (p OAuthProvider) Refresh(ctx context.Context, id, secret, refreshToken string) (OAuthTokens, error) {
	got, err := p.postToken(ctx, id, secret, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	})
	if err != nil {
		return got, err
	}
	if got.AccessToken == "" {
		return got, fmt.Errorf("no access_token in refresh response")
	}
	if got.RefreshToken != "" && got.RefreshToken != refreshToken {
		if err := p.SaveRefreshToken(got.RefreshToken); err != nil {
			return got, fmt.Errorf("save token: %w", err)
		}
	}
	return got, nil
}

func (p OAuthProvider) postToken(ctx context.Context, id, secret string, form url.Values) (OAuthTokens, error) {
	var out OAuthTokens
	if !p.BasicAuth {
		form.Set("client_id", id)
		form.Set("client_secret", secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return out, err
	}
	if p.BasicAuth {
		req.SetBasicAuth(id, secret)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal(body, &e)
		return out, &OAuthTokenError{Status: resp.StatusCode, Code: e.Error, Description: e.Description}
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("%s token answer: %w", p.Title, err)
	}
	return out, nil
}

// OAuthConsentAsk asks the person to sign in to the provider: a choice that
// opens the consent screen (url) on the screen it is chosen on, and あとで.
// Allowed, the screen comes back to the server's callback, which runs the
// want again — so nothing is said after it ("allowed" pressed by hand asked
// it again unallowed).
func (p OAuthProvider) OAuthConsentAsk(why, url string) Proposal {
	label := p.Title + " で許可する"
	return Proposal{
		ID:      "consent",
		Ask:     why + "「" + label + "」で、許可の画面を開きます。",
		Choices: []ProposalChoice{{Label: label, Open: url}, {Label: "あとで"}},
	}
}

// LookupOAuthProvider is the provider named, if the server knows it.
func LookupOAuthProvider(name string) (OAuthProvider, bool) {
	p, ok := oauthProviders[name]
	return p, ok
}
