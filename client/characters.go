package client

// characters.go — the characters (/api/v1/characters): who they are and what
// answers for them (their mind: the agent their mouth requires).

import (
	"fmt"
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

// Lesson is one thing a person taught a character (its bond with the
// character's mouth): GET/POST /api/v1/characters/{id}/lessons.
type Lesson struct {
	ID     string   `json:"id" yaml:"id"`
	Text   string   `json:"text" yaml:"text"`
	Why    string   `json:"why,omitempty" yaml:"why,omitempty"`
	Tags   []string `json:"tags,omitempty" yaml:"tags,omitempty"`
	Source string   `json:"source,omitempty" yaml:"source,omitempty"`
	At     string   `json:"at,omitempty" yaml:"at,omitempty"`
}

// CharacterLessons: what person ("" — the one moving last) taught character
// id; with q, only those the words q would give its mind.
func (c *Client) CharacterLessons(id, person, q string) (string, []Lesson, error) {
	v := url.Values{}
	if person != "" {
		v.Set("for", person)
	}
	if q != "" {
		v.Set("q", q)
	}
	path := "/api/v1/characters/" + url.PathEscape(id) + "/lessons"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out struct {
		For     string   `json:"for"`
		Lessons []Lesson `json:"lessons"`
	}
	if err := c.Request("GET", path, nil, &out); err != nil {
		return "", nil, err
	}
	return out.For, out.Lessons, nil
}

// TeachCharacter keeps l as something person taught character id.
func (c *Client) TeachCharacter(id, person string, l Lesson) (Lesson, error) {
	body := map[string]any{"for": person, "id": l.ID, "text": l.Text, "why": l.Why, "tags": l.Tags, "source": l.Source}
	var out Lesson
	err := c.Request("POST", "/api/v1/characters/"+url.PathEscape(id)+"/lessons", body, &out)
	return out, err
}

// ForgetLesson lets go the lesson person taught character id.
func (c *Client) ForgetLesson(id, person, lesson string) error {
	path := "/api/v1/characters/" + url.PathEscape(id) + "/lessons/" + url.PathEscape(lesson)
	if person != "" {
		path += "?for=" + url.QueryEscape(person)
	}
	return c.Request("DELETE", path, nil, nil)
}

// CharacterAnswer is one answer a character's mind gave, as it is kept.
type CharacterAnswer struct {
	At     string `json:"at"`
	Mind   string `json:"mind,omitempty"`
	From   string `json:"from,omitempty"`
	Said   string `json:"said"`
	Answer string `json:"answer"`
	Chat   bool   `json:"chat,omitempty"`
}

// CharacterAnswers: the latest n answers character id gave (with q, those a
// turn on q would be given), and how many are kept in all.
func (c *Client) CharacterAnswers(id, q string, n int) ([]CharacterAnswer, int, error) {
	v := url.Values{}
	if q != "" {
		v.Set("q", q)
	}
	if n > 0 {
		v.Set("n", fmt.Sprint(n))
	}
	path := "/api/v1/characters/" + url.PathEscape(id) + "/answers"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out struct {
		Answers []CharacterAnswer `json:"answers"`
		Total   int               `json:"total"`
	}
	err := c.Request("GET", path, nil, &out)
	return out.Answers, out.Total, err
}

// SetCharacterMind changes the model that answers for character id ("" for
// none); its context goes on.
func (c *Client) SetCharacterMind(id, agent string, params map[string]any) (*Character, error) {
	var out Character
	err := c.Request("PUT", "/api/v1/characters/"+url.PathEscape(id)+"/mind",
		map[string]any{"agent": agent, "params": params}, &out)
	return &out, err
}
