package server

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	ws "github.com/onelittlenightmusic/want-spec"

	"gopkg.in/yaml.v3"
)

// generateWantID generates a unique ID for a want
func generateWantID() string {
	uuid := make([]byte, 16)
	rand.Read(uuid)
	uuid[6] = (uuid[6] & 0x0f) | 0x40
	uuid[8] = (uuid[8] & 0x3f) | 0x80
	return fmt.Sprintf("want-%x-%x-%x-%x-%x",
		uuid[0:4], uuid[4:6], uuid[6:8], uuid[8:10], uuid[10:16])
}

// JSONResponse sends a JSON response with the given status code
func (s *Server) JSONResponse(w http.ResponseWriter, statusCode int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	if data != nil {
		if err := json.NewEncoder(w).Encode(data); err != nil {
			log.Printf("[ERROR] Failed to encode JSON response: %v", err)
		}
	}
}

// JSONError sends a JSON error response and logs the error
func (s *Server) JSONError(w http.ResponseWriter, r *http.Request, statusCode int, message string, details string) {
	s.globalBuilder.LogAPIOperation(r.Method, r.URL.Path, "", "error", statusCode, message, details)
	s.logError(r, statusCode, message, details, "", "")

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(statusDocument(statusCode, message, details))
}

// statusDocument is an error as a document that says what it is — a
// Kubernetes-style Status (apiVersion mywant.io/v1, kind Status, status
// Failure, code, reason, message) — with error and details beside them, as
// clients have long read it.
func statusDocument(code int, message, details string) map[string]any {
	return map[string]any{
		"apiVersion": "mywant.io/v1",
		"kind":       "Status",
		"status":     "Failure",
		"code":       code,
		"reason":     statusReason(code),
		"message":    message,
		"error":      message,
		"details":    details,
	}
}

// statusReason is a status code's reason, in the words Kubernetes uses.
func statusReason(code int) string {
	switch code {
	case http.StatusBadRequest:
		return "BadRequest"
	case http.StatusUnauthorized:
		return "Unauthorized"
	case http.StatusForbidden:
		return "Forbidden"
	case http.StatusNotFound:
		return "NotFound"
	case http.StatusMethodNotAllowed:
		return "MethodNotAllowed"
	case http.StatusConflict:
		return "Conflict"
	case http.StatusGone:
		return "Gone"
	case http.StatusRequestEntityTooLarge:
		return "RequestEntityTooLarge"
	case http.StatusUnsupportedMediaType:
		return "UnsupportedMediaType"
	case http.StatusUnprocessableEntity:
		return "Invalid"
	case http.StatusTooManyRequests:
		return "TooManyRequests"
	case http.StatusServiceUnavailable:
		return "ServiceUnavailable"
	case http.StatusGatewayTimeout:
		return "Timeout"
	}
	if code >= 500 {
		return "InternalError"
	}
	return "Unknown"
}

// DecodeDocument decodes the body (JSON, or YAML by Content-Type) into
// target, first refusing a document that says it is another kind than kind
// (want-spec's CheckKind: apiVersion and kind may be left out).
func DecodeDocument(r *http.Request, target any, kind string) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("failed to read request body: %w", err)
	}
	var tm struct {
		APIVersion string `json:"apiVersion" yaml:"apiVersion"`
		Kind       string `json:"kind" yaml:"kind"`
	}
	yamlBody := strings.Contains(r.Header.Get("Content-Type"), "yaml")
	if yamlBody {
		_ = yaml.Unmarshal(data, &tm)
	} else {
		_ = json.Unmarshal(data, &tm)
	}
	if err := ws.CheckKind(tm.APIVersion, tm.Kind, kind); err != nil {
		return err
	}
	if yamlBody {
		return yaml.Unmarshal(data, target)
	}
	return json.Unmarshal(data, target)
}

// DecodeRequest decodes the request body into the given target, supporting both JSON and YAML
func DecodeRequest(r *http.Request, target any) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("failed to read request body: %w", err)
	}

	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "yaml") || strings.Contains(contentType, "text/yaml") {
		return yaml.Unmarshal(data, target)
	}
	return json.Unmarshal(data, target)
}

// decodeBody reads the request's body (JSON or YAML) into target; false when
// it does not read, which has then been answered (400). Every handler that
// takes a body starts with it.
func (s *Server) decodeBody(w http.ResponseWriter, r *http.Request, target any) bool {
	if err := DecodeRequest(r, target); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return false
	}
	return true
}

// splitList is a comma-separated query value's parts, empty ones dropped.
func splitList(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// writeYAML answers with v as YAML.
func writeYAML(w http.ResponseWriter, v any) {
	data, err := yaml.Marshal(v)
	if err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(data)
}

// readYAML reads the request's body (YAML, or JSON — YAML's subset) into v.
func readYAML(r *http.Request, v any) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return errors.New("empty body")
	}
	return yaml.Unmarshal(data, v)
}

// httpError is http.Error's, as a Status document (statusDocument): every
// error the API answers with says what it is, in one shape.
func httpError(w http.ResponseWriter, message string, code int) {
	h := w.Header()
	h.Del("Content-Length")
	h.Set("Content-Type", "application/json")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(statusDocument(code, strings.TrimSpace(message), ""))
}
