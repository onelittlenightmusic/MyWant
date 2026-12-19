package client

import "net/url"

// GetWantContext is what a want remembers of each character it has met — the
// bond between them (GET /api/v1/wants/{id}/context); with character, that
// one bond alone.
func (c *Client) GetWantContext(want, character string) (map[string]any, error) {
	path := "/api/v1/wants/" + url.PathEscape(want) + "/context"
	if character != "" {
		path += "?character=" + url.QueryEscape(character)
	}
	var out map[string]any
	if err := c.Request("GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}
