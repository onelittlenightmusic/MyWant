package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	types "mywant/engine/types"
)

// The English words a picture is drawn from (Image Playground): this server's fmtool answers here, else the
// page is handed the ask (warm, suffix, limit, fallback) for its own model. POST /api/v1/art/describe.

// artIconStyle is said after every description: a picture laid on the floor
// under a ball is small, and reads as an icon or not at all. In the language
// the words are in (artLanguages).
const artIconStyle = "simple flat icon, plain background"

// artLanguage is how the words are asked for and finished in one language:
// the person's (their character's display language), so the words they see
// and may change before it is drawn are words they read.
type artLanguage struct {
	name  string // as the model is told it
	words string // how long, as the model is told it
	style string // artIconStyle in it
	sep   string
}

var artLanguages = map[string]artLanguage{
	"en": {name: "English", words: "at most 12 words", style: artIconStyle, sep: ", "},
	"ja": {name: "Japanese", words: "at most 40 characters", style: "シンプルなフラットアイコン、無地の背景", sep: "、"},
}

// artLanguageOf is lang's, else English's — an unknown or unset one is drawn
// from the words Image Playground reads best.
func artLanguageOf(lang string) artLanguage {
	if l, ok := artLanguages[lang]; ok {
		return l
	}
	return artLanguages["en"]
}

// artWordsLimit is how much of the model's description is kept, in characters
// — 12 words asked for, and a model running on past them is cut here.
const artWordsLimit = 140

// artContextLimit is how much of what a want holds the request carries.
const artContextLimit = 400

type artWordsRequest struct {
	Value   string `json:"value"`
	Subtype string `json:"subtype"`
	// Instead: a description already offered, for another one. It is not
	// shown to the model — shown the last one, the model kept close to it, and
	// "another" came out as the same words shuffled — the model is let range
	// wider instead (warm).
	Instead string `json:"instead,omitempty"`
	// Context: a little of what it holds (a note's text, say), for the
	// picture to be about that and not only its name.
	Context string `json:"context,omitempty"`
	// Language: the one the words are in — the person's ("ja", "en").
	Language string `json:"language,omitempty"`
}

type artWordsRecipe struct {
	Ask      string `json:"ask"`
	Warm     bool   `json:"warm"`
	Suffix   string `json:"suffix"`
	Limit    int    `json:"limit"`
	Fallback string `json:"fallback"`
	// Prompt: the words, already — this server had a model to ask.
	Prompt string `json:"prompt,omitempty"`
}

// artWordsRecipeFor is what a model is asked for value's picture, and how its
// answer is made into the words it is drawn from.
func artWordsRecipeFor(req artWordsRequest) artWordsRecipe {
	what := req.Subtype
	if what == "" {
		what = "thing"
	}
	lang := artLanguageOf(req.Language)
	ask := fmt.Sprintf("Describe in %s, in %s, what a small icon-like picture of "+
		"this %s should show: %q. If it is a known landmark, station or place, name it and its most "+
		"recognisable look. Answer with the description only.", lang.name, lang.words, what, req.Value)
	if c := strings.TrimSpace(req.Context); c != "" {
		if r := []rune(c); len(r) > artContextLimit {
			c = string(r[:artContextLimit])
		}
		ask += fmt.Sprintf("\nWhat it holds, to draw from (it may be in Japanese): %q", c)
	}
	return artWordsRecipe{
		Ask:      ask,
		Warm:     strings.TrimSpace(req.Instead) != "",
		Suffix:   lang.sep + lang.style,
		Limit:    artWordsLimit,
		Fallback: req.Value + lang.sep + lang.style,
	}
}

// compose makes a model's answer into the words a picture is drawn from: cut
// to the limit, the icon style after it — or the fallback, for no answer.
func (r artWordsRecipe) compose(said string) string {
	said = strings.TrimSpace(said)
	if said == "" {
		return r.Fallback
	}
	if rs := []rune(said); len(rs) > r.Limit {
		said = string(rs[:r.Limit])
	}
	// The style follows as more of the same sentence: no full stop before it.
	said = strings.TrimRight(said, "。．.、, ")
	return said + r.Suffix
}

// artAskModel is this server's own model — a variable so tests need none.
var artAskModel = types.AskPlain

func (s *Server) describeArt(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		return
	}
	var req artWordsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "bad request", err.Error())
		return
	}
	req.Value = strings.TrimSpace(req.Value)
	if req.Value == "" {
		s.JSONError(w, r, http.StatusBadRequest, "value is required", "")
		return
	}
	recipe := artWordsRecipeFor(req)
	if said, ok := artAskModel(recipe.Ask, recipe.Warm); ok && strings.TrimSpace(said) != "" {
		recipe.Prompt = recipe.compose(said)
	}
	s.JSONResponse(w, http.StatusOK, recipe)
}
