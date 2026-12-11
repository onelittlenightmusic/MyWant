package server

// The board's Agent Card (A2A v1.0): what an agent off the board can ask of
// its wants and tell them — the same outside a person's share sheet is, as
// far as the wants are concerned (spec.answer's outside, spec.hear's
// any-outside). Nothing is on it that a want did not open to the outside:
//
//   - answer skills: each capability a want answers the outside by
//     (spec.answer.outside), "<want>#<capability>";
//   - hear skills: each want that hears from outside (spec.hear any-outside),
//     "<want>#hear", taking what it hears (text, links, photos).
//
//	GET /.well-known/agent-card.json                 the board's card
//	GET /a2a/wants/{name}/agent-card.json             one want's card (404: it opens nothing)
//
// The interface it names (/a2a, JSON-RPC) is where those skills are asked.
// MyWant's API has no authentication of its own: where it is reached through
// an authenticating front (the GUI's Basic auth), the card says so, as the
// request for it came through it.

import (
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/gorilla/mux"

	mywant "mywant/engine/core"
)

const a2aProtocolVersion = "1.0"

type agentCard struct {
	Name                 string                    `json:"name"`
	Description          string                    `json:"description"`
	SupportedInterfaces  []agentInterface          `json:"supportedInterfaces"`
	Version              string                    `json:"version"`
	Capabilities         agentCapabilities         `json:"capabilities"`
	SecuritySchemes      map[string]securityScheme `json:"securitySchemes,omitempty"`
	SecurityRequirements []securityRequirement     `json:"securityRequirements,omitempty"`
	DefaultInputModes    []string                  `json:"defaultInputModes"`
	DefaultOutputModes   []string                  `json:"defaultOutputModes"`
	Skills               []agentSkill              `json:"skills"`
}

type agentInterface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	ProtocolVersion string `json:"protocolVersion"`
}

type agentCapabilities struct {
	Streaming         bool `json:"streaming"`
	PushNotifications bool `json:"pushNotifications"`
}

type securityScheme struct {
	HTTPAuthSecurityScheme *httpAuthScheme `json:"httpAuthSecurityScheme,omitempty"`
}

type httpAuthScheme struct {
	Scheme      string `json:"scheme"`
	Description string `json:"description,omitempty"`
}

type securityRequirement struct {
	Schemes map[string]stringList `json:"schemes"`
}

type stringList struct {
	List []string `json:"list"`
}

type agentSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Examples    []string `json:"examples,omitempty"`
	InputModes  []string `json:"inputModes,omitempty"`
	OutputModes []string `json:"outputModes,omitempty"`
}

// What comes from outside, by what it holds (hear's outside timings), as
// media types.
var outsideTimingModes = map[string]string{
	"text":  "text/plain",
	"url":   "text/uri-list",
	"photo": "image/*",
}

// The tail a capability's description gives what it can do in
// (「…を答えられる」): its name as a skill says what it is about.
var capabilityCanDo = regexp.MustCompile(`(を|が)?(答えられる|調べられる|検索できる|分かる|わかる|教えられる|読める|見られる)$`)

// skillName is a capability's description, its first part, what it can do
// taken off: 「これからのゴルフの予約の一覧を答えられる — …」 is
// 「これからのゴルフの予約の一覧」.
func skillName(c mywant.WantCapabilityDef) string {
	head := strings.TrimSpace(c.Description)
	for _, sep := range []string{" — ", " – ", " - "} {
		if i := strings.Index(head, sep); i >= 0 {
			head = head[:i]
		}
	}
	head = strings.TrimRight(strings.TrimSpace(head), "。.")
	if name := strings.TrimSpace(capabilityCanDo.ReplaceAllString(head, "")); name != "" {
		return name
	}
	return c.Name
}

// answersWhenAsked: a capability that answers (in words or as data) — not
// one that only attends to a need.
func answersWhenAsked(c mywant.WantCapabilityDef) bool {
	return c.Returns != nil || len(c.Reads) > 0 || strings.TrimSpace(c.Prompt) != "" || strings.TrimSpace(c.Skill) != ""
}

// wantSkills are what one want opens to the outside, as skills.
func (s *Server) wantSkills(w *mywant.Want) []agentSkill {
	var out []agentSkill
	def := w.WantTypeDefinition
	if def == nil && s.wantTypeLoader != nil {
		def = s.wantTypeLoader.GetDefinition(w.Metadata.Type)
	}
	if def != nil {
		for _, c := range def.Capabilities {
			if strings.TrimSpace(c.Name) == "" || !answersWhenAsked(c) || !mywant.AnswersOn(w, c.Name, mywant.AnswerOutside) {
				continue
			}
			sk := agentSkill{
				ID:          w.Metadata.Name + capSep + c.Name,
				Name:        skillName(c),
				Description: strings.TrimSpace(c.Description),
				Tags:        []string{"answer", w.Metadata.Type},
				InputModes:  []string{"text/plain"},
				OutputModes: []string{"text/plain"},
			}
			if c.Returns != nil {
				// Answered as data: its items, said by their labels.
				sk.OutputModes = []string{"application/json", "text/plain"}
				sk.Tags = append(sk.Tags, mywant.ReturnsLabels(*c.Returns)...)
			}
			out = append(out, sk)
		}
	}
	for _, h := range w.GetSpec().Hear {
		if h.Type != mywant.HearOutside {
			continue
		}
		var modes []string
		for _, t := range h.Timings {
			if m, ok := outsideTimingModes[t]; ok {
				modes = append(modes, m)
			}
		}
		if len(modes) == 0 {
			modes = []string{"text/plain", "text/uri-list", "image/*"}
		}
		name := "「" + w.Metadata.Name + "」に伝える"
		desc := name
		tags := []string{"hear", w.Metadata.Type}
		// A character's mouth: what is said is said to the character, and
		// their mind answers.
		if w.Metadata.Type == characterChatWantType {
			if c, ok := mywant.GetCharacter(w.GetStringParam("character_id", "")); ok {
				name = "「" + c.Name + "」に話しかける"
				desc = c.Name + " に話しかけると、" + c.Name + " が答える"
				tags = append(tags, "character")
			}
		}
		if def != nil && def.Hearing != nil && w.Metadata.Type != characterChatWantType {
			if d := strings.TrimSpace(def.Hearing.Description); d != "" {
				desc = d
			}
			if k := strings.TrimSpace(def.Hearing.Kind); k != "" {
				tags = append(tags, k)
			}
		}
		out = append(out, agentSkill{
			ID:          w.Metadata.Name + capSep + "hear",
			Name:        name,
			Description: desc,
			Tags:        tags,
			InputModes:  modes,
			OutputModes: []string{"text/plain"},
		})
		break
	}
	return out
}

// baseURL is where the request came from, as the asker reached it: behind a
// front (a proxy, Fly's edge), its forwarded scheme.
func baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		scheme = strings.TrimSpace(strings.Split(p, ",")[0])
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host = strings.TrimSpace(strings.Split(h, ",")[0])
	}
	return scheme + "://" + host
}

// card is a card with these skills, for this request.
func (s *Server) card(r *http.Request, name, description string, skills []agentSkill) agentCard {
	version, _ := mywant.BuildInfo()
	if version == "" {
		version = "dev"
	}
	if skills == nil {
		skills = []agentSkill{}
	}
	c := agentCard{
		Name:        name,
		Description: description,
		SupportedInterfaces: []agentInterface{{
			URL: baseURL(r) + "/a2a", ProtocolBinding: "JSONRPC", ProtocolVersion: a2aProtocolVersion,
		}},
		Version:            version,
		Capabilities:       agentCapabilities{},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain", "application/json"},
		Skills:             skills,
	}
	// Asked for through an authenticating front (Basic): asked of through it.
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Authorization")), "basic ") {
		c.SecuritySchemes = map[string]securityScheme{
			"basicAuth": {HTTPAuthSecurityScheme: &httpAuthScheme{Scheme: "Basic", Description: "The MyWant server's own credentials"}},
		}
		c.SecurityRequirements = []securityRequirement{{Schemes: map[string]stringList{"basicAuth": {List: []string{}}}}}
	}
	return c
}

// GET /.well-known/agent-card.json
func (s *Server) boardAgentCard(w http.ResponseWriter, r *http.Request) {
	var skills []agentSkill
	for _, want := range s.boardWants() {
		skills = append(skills, s.wantSkills(want)...)
	}
	sort.SliceStable(skills, func(i, j int) bool { return skills[i].ID < skills[j].ID })
	w.Header().Set("Cache-Control", "no-store")
	s.JSONResponse(w, http.StatusOK, s.card(r, "MyWant",
		"A MyWant board: what its wants answer when asked from outside, and what they hear when told", skills))
}

// GET /a2a/wants/{name}/agent-card.json
func (s *Server) wantAgentCard(w http.ResponseWriter, r *http.Request) {
	want := s.findWantByIDOrName(mux.Vars(r)["name"])
	if want == nil || want.GetLabels()[robotArchived] == "true" {
		s.JSONError(w, r, http.StatusNotFound, "want not found", mux.Vars(r)["name"])
		return
	}
	skills := s.wantSkills(want)
	if len(skills) == 0 {
		s.JSONError(w, r, http.StatusNotFound, "this want opens nothing to the outside", want.Metadata.Name)
		return
	}
	desc := want.Metadata.Type
	if want.WantTypeDefinition != nil && strings.TrimSpace(want.WantTypeDefinition.Metadata.Title) != "" {
		desc = want.WantTypeDefinition.Metadata.Title
	}
	w.Header().Set("Cache-Control", "no-store")
	s.JSONResponse(w, http.StatusOK, s.card(r, want.Metadata.Name, desc, skills))
}
