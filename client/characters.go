package client

// characters.go — the characters (/api/v1/characters): who they are and what
// answers for them (their mind: the agent their mouth requires).

import (
	"net/url"
)

// CharacterMind is a character's mind: a capability labelled mind (an agent
// gives it) and what that agent is started with.
type CharacterMind struct {
	Agent  string         `json:"agent" yaml:"agent"`
	Params map[string]any `json:"params,omitempty" yaml:"params,omitempty"`
}

// Character is a character as the API gives it, the parts the CLI reads.
type Character struct {
	ID     string            `json:"id" yaml:"id"`
	Name   string            `json:"name" yaml:"name"`
	Avatar string            `json:"avatar,omitempty" yaml:"avatar,omitempty"`
	Color  string            `json:"color,omitempty" yaml:"color,omitempty"`
	Mind   *CharacterMind    `json:"mind,omitempty" yaml:"mind,omitempty"`
}

// ListCharacters is every character.
func (c *Client) ListCharacters() ([]Character, error) {
	var out struct {
		Characters []Character `json:"characters"`
	}
	if err := c.Request("GET", "/api/v1/characters", nil, &out); err != nil {
		return nil, err
	}
	return out.Characters, nil
}

// GetCharacter is one character by id.
func (c *Client) GetCharacter(id string) (*Character, error) {
	var out Character
	if err := c.Request("GET", "/api/v1/characters/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateCharacter makes a character (with its mind, when given).
func (c *Client) CreateCharacter(ch Character) (*Character, error) {
	var out Character
	if err := c.Request("POST", "/api/v1/characters", ch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteCharacter removes a character.
// SetCharacterLabel sets one of a character's labels (ask-before-change=false, …).
func (c *Client) SetCharacterLabel(id, key, value string) error {
	return c.Request("POST", "/api/v1/characters/"+url.PathEscape(id)+"/labels", map[string]string{"key": key, "value": value}, nil)
}

// RemoveCharacterLabel takes one of a character's labels off.
func (c *Client) RemoveCharacterLabel(id, key string) error {
	return c.Request("DELETE", "/api/v1/characters/"+url.PathEscape(id)+"/labels/"+url.PathEscape(key), nil, nil)
}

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
