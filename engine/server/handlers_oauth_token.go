package server

// handlers_oauth_token.go — the server's token of a service it signs in to
// (types/oauth_token.go), lent to a want's own script:
//
//	POST /api/v1/wants/{id}/oauth/{provider}/token  {"scope", "purpose"?, "ask_consent"?, "renew"?}
//	POST /api/v1/wants/{id}/google/token            (the same, provider google)
//	  → {"access_token"}                     a short-lived access token for scope
//	  → 409 {"consent_url", "reason"?}       the person has to sign in first
//
// A type need not be built into the engine to use a service the server signs
// in to: its script asks for an access token here (Gmail with Google's, the
// spotify type with Spotify's). Only for the scopes its type declares (label
// <provider>-scopes) — a script cannot reach the rest of the account through
// it — and never the refresh token or the app's secret, which stay on the
// server. With none able to, the want's auth_url is set to the consent screen
// and, for a provider that asks on the board (Google), the person is asked
// there, as the built-in types do; ask_consent asks again when the service
// refused the token for want of the scope.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	mywant "mywant/engine/core"
	"mywant/engine/types"

	"github.com/gorilla/mux"
)

// GoogleScopesLabel is the type label naming the Google scopes its scripts
// may ask for, space- or comma-separated.
const GoogleScopesLabel = "google-scopes"

// scopesLabel is the type label naming the provider's scopes its scripts may
// ask for: google-scopes, spotify-scopes.
func scopesLabel(provider string) string { return provider + "-scopes" }

// typeScopes are the provider's scopes a type declares.
func (s *Server) typeScopes(wantType, provider string) []string {
	if s.wantTypeLoader == nil {
		return nil
	}
	def := s.wantTypeLoader.GetDefinition(wantType)
	if def == nil {
		return nil
	}
	return splitScopes(def.Metadata.Labels[scopesLabel(provider)])
}

// declaredGoogleScopes are the Google scopes every type loaded now declares:
// the consent screen asks for them with the built-in ones, so one consent
// covers every Google want of the server.
func (s *Server) declaredGoogleScopes() []string {
	if s.wantTypeLoader == nil {
		return nil
	}
	var out []string
	for _, def := range s.wantTypeLoader.GetAll() {
		out = append(out, splitScopes(def.Metadata.Labels[GoogleScopesLabel])...)
	}
	return out
}

func splitScopes(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' || r == '\n' || r == '\t' })
}

// wantGoogleToken is wantOAuthToken for Google, at the path Gmail asks on.
func (s *Server) wantGoogleToken(w http.ResponseWriter, r *http.Request) {
	s.lendOAuthToken(w, r, "google")
}

func (s *Server) wantOAuthToken(w http.ResponseWriter, r *http.Request) {
	s.lendOAuthToken(w, r, mux.Vars(r)["provider"])
}

func (s *Server) lendOAuthToken(w http.ResponseWriter, r *http.Request, provider string) {
	p, ok := types.LookupOAuthProvider(provider)
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Unknown provider", "the server signs in to no "+provider)
		return
	}
	want := s.findWantByIDOrName(mux.Vars(r)["id"])
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	var body struct {
		Scope      string `json:"scope"`
		Purpose    string `json:"purpose"`
		AskConsent bool   `json:"ask_consent"`
		Renew      bool   `json:"renew"` // the service refused the last one lent
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	asked := splitScopes(body.Scope)
	if len(asked) == 0 {
		s.JSONError(w, r, http.StatusBadRequest, "No scope", "scope names the "+p.Title+" scopes wanted")
		return
	}
	declared := map[string]bool{}
	for _, sc := range s.typeScopes(want.Metadata.Type, provider) {
		declared[sc] = true
	}
	for _, sc := range asked {
		if !declared[sc] {
			s.JSONError(w, r, http.StatusForbidden, "Scope not declared",
				want.Metadata.Type+" does not declare "+sc+" (type label "+scopesLabel(provider)+")")
			return
		}
	}
	scope := strings.Join(asked, " ")
	purpose := strings.TrimSpace(body.Purpose)
	if purpose == "" {
		purpose = want.Metadata.Type
	}
	var (
		token string
		err   error
	)
	if body.AskConsent {
		err = p.AskConsent(want, scope, "")
	} else {
		if body.Renew {
			p.DropAccess(scope)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		token, err = p.Access(ctx, want, scope)
		cancel()
	}
	if errors.Is(err, types.ErrOAuthConsent) {
		url := p.ConsentURL(want, scope)
		if p.AskOnBoard {
			want.AskPerson(purpose+" の許可", []mywant.Proposal{p.OAuthConsentAsk(purpose+" には "+p.Title+" の許可が要ります。", url)})
		}
		out := map[string]any{"consent_url": url}
		if why := strings.TrimPrefix(strings.TrimPrefix(err.Error(), types.ErrOAuthConsent.Error()), ": "); why != "" {
			out["reason"] = why // what the service said: "Refresh token revoked"
		}
		s.JSONResponse(w, http.StatusConflict, out)
		return
	}
	if err != nil {
		s.JSONError(w, r, http.StatusBadGateway, p.Title+" token", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"access_token": token})
}
