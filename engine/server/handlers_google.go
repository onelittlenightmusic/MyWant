package server

// handlers_google.go — the server's one Google token, lent to a want's own
// script:
//
//	POST /api/v1/wants/{id}/google/token  {"scope", "purpose"?, "ask_consent"?}
//	  → {"access_token"}            a short-lived access token for scope
//	  → 409 {"consent_url"}         the person has to allow it first
//
// A Google type need not be built into the engine to use the token the
// Drive backup and the calendar share (types/google_token.go): a custom
// type's script asks for an access token here (pysdk: Want.google_token).
// Only for the scopes its type declares (label google-scopes) — a script
// cannot reach the rest of the account through it — and never the refresh
// token, which stays on the server. With none able to, the want's auth_url
// is set to Google's consent screen and the person asked on the board, as
// the built-in types do; ask_consent asks again when Google refused the
// token for want of the scope.

import (
	"context"
	"encoding/json"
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

// typeGoogleScopes are the Google scopes a type declares.
func (s *Server) typeGoogleScopes(wantType string) []string {
	if s.wantTypeLoader == nil {
		return nil
	}
	def := s.wantTypeLoader.GetDefinition(wantType)
	if def == nil {
		return nil
	}
	return splitScopes(def.Metadata.Labels[GoogleScopesLabel])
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

func (s *Server) wantGoogleToken(w http.ResponseWriter, r *http.Request) {
	want := s.findWantByIDOrName(mux.Vars(r)["id"])
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}
	var body struct {
		Scope      string `json:"scope"`
		Purpose    string `json:"purpose"`
		AskConsent bool   `json:"ask_consent"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	asked := splitScopes(body.Scope)
	if len(asked) == 0 {
		s.JSONError(w, r, http.StatusBadRequest, "No scope", "scope names the Google scopes wanted")
		return
	}
	declared := map[string]bool{}
	for _, sc := range s.typeGoogleScopes(want.Metadata.Type) {
		declared[sc] = true
	}
	for _, sc := range asked {
		if !declared[sc] {
			s.JSONError(w, r, http.StatusForbidden, "Scope not declared",
				want.Metadata.Type+" does not declare "+sc+" (type label "+GoogleScopesLabel+")")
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
		err = types.GoogleAskConsent(want, scope)
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		token, err = types.GoogleAccess(ctx, want, scope)
		cancel()
	}
	if types.IsGoogleConsent(err) {
		url := types.GoogleConsentURL(want, scope)
		want.AskPerson(purpose+" の許可", []mywant.Proposal{{
			ID:      "consent",
			Ask:     purpose + " には Google の許可が要ります。このページで許可してください：" + url,
			Choices: []mywant.ProposalChoice{{Label: "許可しました", Action: mywant.ProposeRestart}, {Label: "あとで"}},
		}})
		s.JSONResponse(w, http.StatusConflict, map[string]any{"consent_url": url})
		return
	}
	if err != nil {
		s.JSONError(w, r, http.StatusBadGateway, "Google token", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"access_token": token})
}
