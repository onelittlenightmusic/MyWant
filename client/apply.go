package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"gopkg.in/yaml.v3"
)

// Apply, as kubectl does it: each document is sent to where its kind lives,
// read from the server (GET /api/v1/kinds) — there is no endpoint that takes
// every kind. See engine/server/apply.go for what the server does with it.

// KindInfo is one kind the server knows: where it lives, whether apply takes
// it, and if not, what to use instead.
type KindInfo struct {
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Applyable bool   `json:"applyable"`
	Instead   string `json:"instead,omitempty"`
	NameField string `json:"nameField,omitempty"`
}

// ApplyResult is what the server did with one document.
type ApplyResult struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	ID     string `json:"id,omitempty"`
	Result string `json:"result"` // created, configured, unchanged
}

// Kinds is every kind the server knows, by name.
func (c *Client) Kinds() (map[string]KindInfo, error) {
	resp, err := c.doRequest("GET", "/api/v1/kinds", nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Kinds []KindInfo `json:"kinds"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	kinds := map[string]KindInfo{}
	for _, k := range out.Kinds {
		kinds[k.Kind] = k
	}
	return kinds, nil
}

// FindKind is the kind a word names — its name, any case, or where it lives
// (Want, want, wants; WantType, want-types).
func FindKind(kinds map[string]KindInfo, word string) (KindInfo, bool) {
	w := strings.ToLower(strings.ReplaceAll(word, "-", ""))
	for _, k := range kinds {
		name := strings.ToLower(k.Kind)
		path := strings.ToLower(strings.ReplaceAll(k.Path, "-", ""))
		if w == name || w == path || w == name+"s" {
			return k, true
		}
	}
	return KindInfo{}, false
}

// Document is one document of a file: its kind, what names it, and itself.
type Document struct {
	Kind string
	// Key is where it is sent: its id, else its name ("-" for one the
	// server names, a thing without an id).
	Key  string
	Body []byte // YAML
	// Source says where in the file it was, for messages.
	Source string
}

// ReadDocuments splits a file into its documents ("---" between them, JSON
// too); a list (kind XList, items) is its items.
func ReadDocuments(data []byte, source string) ([]Document, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []Document
	for i := 1; ; i++ {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: document %d: %w", source, i, err)
		}
		if doc == nil {
			continue
		}
		kind, _ := doc["kind"].(string)
		if items, ok := doc["items"].([]any); ok && strings.HasSuffix(kind, "List") {
			for j, it := range items {
				m, ok := it.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("%s: document %d: items[%d] is not a document", source, i, j)
				}
				if _, has := m["kind"]; !has {
					m["kind"] = strings.TrimSuffix(kind, "List")
				}
				if _, has := m["apiVersion"]; !has {
					m["apiVersion"] = doc["apiVersion"]
				}
				d, err := documentOf(m, fmt.Sprintf("%s: document %d, items[%d]", source, i, j))
				if err != nil {
					return nil, err
				}
				docs = append(docs, d)
			}
			continue
		}
		d, err := documentOf(doc, fmt.Sprintf("%s: document %d", source, i))
		if err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	return docs, nil
}

func documentOf(doc map[string]any, source string) (Document, error) {
	kind, _ := doc["kind"].(string)
	if kind == "" {
		return Document{}, fmt.Errorf("%s: no kind", source)
	}
	body, err := yaml.Marshal(doc)
	if err != nil {
		return Document{}, fmt.Errorf("%s: %w", source, err)
	}
	return Document{Kind: kind, Key: keyOf(doc), Body: body, Source: source}, nil
}

// keyOf is what names a document: its id, else its name.
func keyOf(doc map[string]any) string {
	md, _ := doc["metadata"].(map[string]any)
	for _, v := range []any{md["id"], doc["id"], md["name"], doc["name"]} {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return "-"
}

// Apply sends one document to where its kind lives, laid over the one of its
// name or id there, or made. dryRun: says what it would do, does nothing.
func (c *Client) Apply(k KindInfo, d Document, dryRun bool) (ApplyResult, error) {
	path := "/api/v1/" + k.Path + "/" + url.PathEscape(d.Key)
	if dryRun {
		path += "?dryRun=true"
	}
	resp, err := c.doRequest("PATCH", path, d.Body, "application/apply-patch+yaml")
	if err != nil {
		return ApplyResult{}, err
	}
	defer resp.Body.Close()
	var res ApplyResult
	return res, json.NewDecoder(resp.Body).Decode(&res)
}

// AppliedDocument is the document of one of a kind by name or id, as apply
// lays a document over it (no status) — to change and apply again.
func (c *Client) AppliedDocument(k KindInfo, key string) (map[string]any, error) {
	resp, err := c.doRequest("GET", "/api/v1/"+k.Path+"/"+url.PathEscape(key)+"?form=apply", nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var doc map[string]any
	return doc, json.NewDecoder(resp.Body).Decode(&doc)
}

// DeleteDocument deletes the one a document names, found as apply finds it
// (by id, else name; a thing by its catalog and value) — asked of the server
// with a dry run — and deleted by what its kind's endpoint knows it by.
func (c *Client) DeleteDocument(k KindInfo, d Document) (string, error) {
	res, err := c.Apply(k, d, true)
	if err != nil {
		return "", err
	}
	if res.Result == "created" || res.ID == "" {
		return "", fmt.Errorf("no %s %s here", k.Kind, d.Key)
	}
	resp, err := c.doRequest("DELETE", "/api/v1/"+k.Path+"/"+url.PathEscape(res.ID), nil, "application/json")
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return nonEmpty(res.Name, res.ID), nil
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
