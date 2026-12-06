package client

// murmurs.go — what is said on the board (/api/v1/murmurs), as want-spec's
// Murmur.

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	ws "github.com/onelittlenightmusic/want-spec"
)

// MurmurQuery narrows a list of murmurs; each left empty asks for any.
type MurmurQuery struct {
	From, To, Type, Timing, Since string
	// Want with As (speaker | hearer, or both when empty): one want's.
	Want, As string
	Limit    int
}

func (q MurmurQuery) values() url.Values {
	v := url.Values{}
	for k, s := range map[string]string{"from": q.From, "to": q.To, "type": q.Type, "timing": q.Timing, "since": q.Since, "as": q.As} {
		if s != "" {
			v.Set(k, s)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	return v
}

// ListMurmurs is the murmurs said, newest first.
func (c *Client) ListMurmurs(q MurmurQuery) ([]ws.Murmur, error) {
	v := q.values()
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

// CreateMurmur says a murmur from outside (from Outside, to a want or every want
// that hears from outside); the murmur as the server kept it.
func (c *Client) CreateMurmur(m *ws.Murmur) (*ws.Murmur, error) {
	var out ws.Murmur
	if err := c.Request("POST", "/api/v1/murmurs", m, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WatchMurmurs hands each murmur said from now on that q asks for (its From,
// To, Type, Timing — GET /api/v1/murmurs?watch=true), until the stream ends
// or seen returns false.
func (c *Client) WatchMurmurs(q MurmurQuery, seen func(ws.Murmur) bool) error {
	v := q.values()
	v.Del("limit")
	v.Del("since")
	v.Set("watch", "true")
	stream := *c
	stream.HTTPClient = &http.Client{} // no timeout: it stays open
	resp, err := stream.doRequest("GET", "/api/v1/murmurs?"+v.Encode(), nil, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var m ws.Murmur
		if json.Unmarshal([]byte(data), &m) != nil {
			continue
		}
		if !seen(m) {
			return nil
		}
	}
	return sc.Err()
}
