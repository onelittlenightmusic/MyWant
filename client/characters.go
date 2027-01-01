package client

// characters.go — the characters (/api/v1/characters): who they are, what
// answers for them (their mind: the agent their mouth requires) and what they
// look after. Made, changed and shown as want-spec's Character document.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	ws "github.com/onelittlenightmusic/want-spec"
)

// CharacterMind is a character's mind: a capability labelled mind (an agent
// gives it) and what that agent is started with.
type CharacterMind struct {
	Agent  string         `json:"agent" yaml:"agent"`
	Params map[string]any `json:"params,omitempty" yaml:"params,omitempty"`
}

// Character is the parts of a character the CLI reads.
type Character struct {
	ID     string         `json:"id" yaml:"id"`
	Name   string         `json:"name" yaml:"name"`
	Avatar string         `json:"avatar,omitempty" yaml:"avatar,omitempty"`
	Color  string         `json:"color,omitempty" yaml:"color,omitempty"`
	Mind   *CharacterMind `json:"mind,omitempty" yaml:"mind,omitempty"`
}

// ListCharacters is every character.
func (c *Client) ListCharacters() ([]Character, error) {
	docs, err := c.CharacterDocuments()
	out := make([]Character, 0, len(docs))
	for _, d := range docs {
		out = append(out, characterOf(d))
	}
	return out, err
}

// characterOf is the parts of a document the CLI reads.
func characterOf(d ws.Character) Character {
	c := Character{ID: d.Metadata.ID, Name: d.Metadata.Name, Avatar: d.Spec.Avatar, Color: d.Spec.Color}
	if m := d.Spec.Mind; m != nil {
		c.Mind = &CharacterMind{Agent: m.Agent, Params: m.Params}
	}
	return c
}

// CharacterDocuments is every character as a document (want-spec's Character).
func (c *Client) CharacterDocuments() ([]ws.Character, error) {
	var out struct {
		Items []ws.Character `json:"items"`
	}
	err := c.Request("GET", "/api/v1/characters?form=spec", nil, &out)
	return out.Items, err
}

// CharacterDocument is one character as a document.
func (c *Client) CharacterDocument(id string) (*ws.Character, error) {
	var out ws.Character
	if err := c.Request("GET", "/api/v1/characters/"+url.PathEscape(id)+"?form=spec", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateCharacter makes the character a document is of.
func (c *Client) CreateCharacter(doc ws.Character) (*ws.Character, error) {
	var out ws.Character
	if err := c.Request("POST", "/api/v1/characters", doc, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ApplyCharacter lays a Character document (YAML or JSON) on the character it
// names, or makes one: the character as it is now.
func (c *Client) ApplyCharacter(doc []byte) (*ws.Character, error) {
	raw, err := c.RawRequest("POST", "/api/v1/characters/apply", doc, "application/yaml")
	if err != nil {
		return nil, err
	}
	var out ws.Character
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetCharacterWatch changes what a character looks after: the fields given of
// its spec.watch, the rest as they are.
func (c *Client) SetCharacterWatch(id string, watch map[string]any) (*ws.Character, error) {
	doc, err := json.Marshal(map[string]any{
		"apiVersion": ws.ResourceAPIVersion, "kind": ws.CharacterKind,
		"metadata": map[string]any{"id": id}, "spec": map[string]any{"watch": watch},
	})
	if err != nil {
		return nil, err
	}
	return c.ApplyCharacter(doc)
}

// TellThemeNow sends character id to tell person (empty: whoever moved last)
// what its triggers hold now, though told today or held (POST
// /characters/{id}/theme): what it tells.
func (c *Client) TellThemeNow(id, person string) (string, error) {
	path := "/api/v1/characters/" + url.PathEscape(id) + "/theme"
	if person != "" {
		path += "?for=" + url.QueryEscape(person)
	}
	b, err := c.RawRequest("POST", path, nil, "application/json")
	if err != nil {
		return "", err
	}
	var out struct {
		Tell struct {
			Text string `json:"text"`
		} `json:"tell"`
	}
	_ = json.Unmarshal(b, &out)
	return out.Tell.Text, nil
}

// ExportCharacters is characters (all, no ids given) as a CharacterList, YAML.
func (c *Client) ExportCharacters(ids []string) ([]byte, error) {
	path := "/api/v1/characters/export"
	if len(ids) > 0 {
		path += "?ids=" + url.QueryEscape(strings.Join(ids, ","))
	}
	return c.RawRequest("POST", path, nil, "application/yaml")
}

// ImportCharacters reads a CharacterList back in: the ids of those in it.
func (c *Client) ImportCharacters(list []byte) ([]string, error) {
	raw, err := c.RawRequest("POST", "/api/v1/characters/import", list, "application/yaml")
	if err != nil {
		return nil, err
	}
	var out struct {
		Imported []string `json:"imported"`
	}
	err = json.Unmarshal(raw, &out)
	return out.Imported, err
}

// Tell is what a capability of a want type can tell a person unasked, for a
// character that looks after it.
type Tell struct {
	WantType    string `json:"wantType" yaml:"wantType"`
	Capability  string `json:"capability" yaml:"capability"`
	Description string `json:"description" yaml:"description"`
	Say         string `json:"say" yaml:"say"`
}

// ListTells is every one a trigger can name.
func (c *Client) ListTells() ([]Tell, error) {
	var out struct {
		Tells []Tell `json:"tells"`
	}
	err := c.Request("GET", "/api/v1/tells", nil, &out)
	return out.Tells, err
}

// SetCharacterLabel sets one of a character's labels (ask-before-change=false, …).
func (c *Client) SetCharacterLabel(id, key, value string) error {
	return c.Request("POST", "/api/v1/characters/"+url.PathEscape(id)+"/labels", map[string]string{"key": key, "value": value}, nil)
}

// RemoveCharacterLabel takes one of a character's labels off.
func (c *Client) RemoveCharacterLabel(id, key string) error {
	return c.Request("DELETE", "/api/v1/characters/"+url.PathEscape(id)+"/labels/"+url.PathEscape(key), nil, nil)
}

// DeleteCharacter removes a character.
func (c *Client) DeleteCharacter(id string) error {
	return c.Request("DELETE", "/api/v1/characters/"+url.PathEscape(id), nil, nil)
}

// Mind is a capability a character's mind can be (labelled mind).
type Mind struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Labels      map[string]string `json:"labels"`
}

// ListMinds is the capabilities a character's mind is chosen from: those
// labelled mind (its value the protocol, e.g. acp).
func (c *Client) ListMinds() ([]Mind, error) {
	var out struct {
		Capabilities []Mind `json:"capabilities"`
	}
	if err := c.Request("GET", "/api/v1/capabilities", nil, &out); err != nil {
		return nil, err
	}
	minds := out.Capabilities[:0]
	for _, m := range out.Capabilities {
		if m.Labels["mind"] != "" {
			minds = append(minds, m)
		}
	}
	return minds, nil
}

// CharacterOffer is one thing a character may offer a person, from their
// story with the wants (GET /api/v1/characters/{id}/offers).
type CharacterOffer struct {
	Key  string `json:"key"`
	Want string `json:"want"`
	Text string `json:"text"`
	Ask  string `json:"ask"`
}

// CharacterOffers: what character id may offer person ("" — the one moving
// last), and who that is.
func (c *Client) CharacterOffers(id, person string) (string, []CharacterOffer, error) {
	path := "/api/v1/characters/" + url.PathEscape(id) + "/offers"
	if person != "" {
		path += "?for=" + url.QueryEscape(person)
	}
	var out struct {
		For    string           `json:"for"`
		Offers []CharacterOffer `json:"offers"`
	}
	if err := c.Request("GET", path, nil, &out); err != nil {
		return "", nil, err
	}
	return out.For, out.Offers, nil
}

// CharacterContext is one of a character's contexts, as listed.
type CharacterContext struct {
	Name    string `json:"name"`
	Entries int    `json:"entries"`
	LastAt  string `json:"last_at"`
	Current bool   `json:"current"`
}

// ContextEntry is one turn of a context: what was said and answered (or read in).
type ContextEntry struct {
	At     string `json:"at" yaml:"at"`
	Kind   string `json:"kind" yaml:"kind"`
	Mind   string `json:"mind,omitempty" yaml:"mind,omitempty"`
	From   string `json:"from,omitempty" yaml:"from,omitempty"`
	Said   string `json:"said" yaml:"said"`
	Answer string `json:"answer,omitempty" yaml:"answer,omitempty"`
	Source string `json:"source,omitempty" yaml:"source,omitempty"`
}

// ContextEntryIn is what is read into a context: said to it, by whom, from where.
type ContextEntryIn struct {
	Said   string `json:"said"`
	From   string `json:"from,omitempty"`
	Source string `json:"source,omitempty"`
}

func contextsPath(character string) string {
	return "/api/v1/characters/" + url.PathEscape(character) + "/contexts"
}

// ListContexts: character's contexts, and the one in use.
func (c *Client) ListContexts(character string) (string, []CharacterContext, error) {
	var out struct {
		Current  string             `json:"current"`
		Contexts []CharacterContext `json:"contexts"`
	}
	err := c.Request("GET", contextsPath(character), nil, &out)
	return out.Current, out.Contexts, err
}

// CreateContext makes character's context name, with entries read in.
func (c *Client) CreateContext(character, name string, entries []ContextEntryIn) error {
	return c.Request("POST", contextsPath(character), map[string]any{"name": name, "entries": entries}, nil)
}

// UseContext puts character's context name in use.
func (c *Client) UseContext(character, name string) error {
	return c.Request("POST", contextsPath(character)+"/"+url.PathEscape(name)+"/use", map[string]any{}, nil)
}

// GetContext: the latest n entries of character's context name (with q,
// those a turn on q is given), and how many it holds.
func (c *Client) GetContext(character, name, q string, n int) ([]ContextEntry, int, error) {
	v := url.Values{}
	if q != "" {
		v.Set("q", q)
	}
	if n > 0 {
		v.Set("n", fmt.Sprint(n))
	}
	path := contextsPath(character) + "/" + url.PathEscape(name)
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out struct {
		Entries []ContextEntry `json:"entries"`
		Total   int            `json:"total"`
	}
	err := c.Request("GET", path, nil, &out)
	return out.Entries, out.Total, err
}

// ImportContext reads entries into character's context name.
func (c *Client) ImportContext(character, name string, entries []ContextEntryIn) (int, error) {
	var out struct {
		Added int `json:"added"`
	}
	err := c.Request("POST", contextsPath(character)+"/"+url.PathEscape(name)+"/entries", map[string]any{"entries": entries}, &out)
	return out.Added, err
}

// DeleteContext removes character's context name.
func (c *Client) DeleteContext(character, name string) error {
	return c.Request("DELETE", contextsPath(character)+"/"+url.PathEscape(name), nil, nil)
}

// SetCharacterMind changes the model that answers for character id ("" for
// none); its context goes on.
func (c *Client) SetCharacterMind(id, agent string, params map[string]any) (*Character, error) {
	var doc ws.Character
	err := c.Request("PUT", "/api/v1/characters/"+url.PathEscape(id)+"/mind",
		map[string]any{"agent": agent, "params": params}, &doc)
	out := characterOf(doc)
	return &out, err
}

// SetCharacterRide changes the vehicle a person rides with a character in
// ("" or piggyback: on their shoulders).
func (c *Client) SetCharacterRide(id, vehicle string) (*Character, error) {
	var doc ws.Character
	err := c.Request("PUT", "/api/v1/characters/"+url.PathEscape(id)+"/ride", map[string]any{"vehicle": vehicle}, &doc)
	out := characterOf(doc)
	return &out, err
}
