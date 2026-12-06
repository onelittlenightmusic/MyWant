package client

// murmurs.go — what is said on the board (/api/v1/murmurs), as want-spec's
// Murmur.

import (
	"net/url"
	"strconv"

	ws "github.com/onelittlenightmusic/want-spec"
)

// MurmurQuery narrows a list of murmurs; each left empty asks for any.
type MurmurQuery struct {
	From, To, Type, Timing, Since string
	// Want with As (speaker | hearer, or both when empty): one want's.
	Want, As string
	Limit    int
}

// ListMurmurs is the murmurs said, newest first.
func (c *Client) ListMurmurs(q MurmurQuery) ([]ws.Murmur, error) {
	v := url.Values{}
	for k, s := range map[string]string{"from": q.From, "to": q.To, "type": q.Type, "timing": q.Timing, "since": q.Since, "as": q.As} {
		if s != "" {
			v.Set(k, s)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	path := "/api/v1/murmurs"
	if q.Want != "" {
		path = "/api/v1/wants/" + url.PathEscape(q.Want) + "/murmurs"
	}
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out ws.MurmurList
	if err := c.Request("GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// GetMurmur is one murmur.
func (c *Client) GetMurmur(id string) (*ws.Murmur, error) {
	var out ws.Murmur
	if err := c.Request("GET", "/api/v1/murmurs/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SayMurmur says a murmur from outside (from Outside, to a want or every want
// that hears from outside); the murmur as the server kept it.
func (c *Client) SayMurmur(m *ws.Murmur) (*ws.Murmur, error) {
	var out ws.Murmur
	if err := c.Request("POST", "/api/v1/murmurs", m, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
