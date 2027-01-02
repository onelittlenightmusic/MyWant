package server

import (
	"mywant/engine/safefile"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// CaptureTarget: the one tile whose constellation captures go into, aimed by the board's capture skill and
// kept by the server, so the extension and the phone capture (/things/share `capture`) into the same net.
type CaptureTarget struct {
	ID            string `json:"id"            yaml:"id"`
	Kind          string `json:"kind"          yaml:"kind"`
	Constellation string `json:"constellation" yaml:"constellation"`
	Label         string `json:"label"         yaml:"label"`
	// Name is what to offer a constellation of the tile as, when it is named
	// at the first capture — else Label.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`
}

// captureTargetStore persists the target to ~/.mywant/capture-target.yaml.
// One target; none is no file (or an empty one).
type captureTargetStore struct {
	path string
	mu   sync.Mutex
}

var captureTargets = &captureTargetStore{}

func (c *captureTargetStore) file() string {
	if c.path != "" {
		return c.path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "capture-target.yaml"
	}
	return filepath.Join(home, ".mywant", "capture-target.yaml")
}

// Get answers the target, or nil when the net is down.
func (c *captureTargetStore) Get() *CaptureTarget {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := os.ReadFile(c.file())
	if err != nil {
		return nil
	}
	var t CaptureTarget
	if yaml.Unmarshal(data, &t) != nil || t.ID == "" {
		return nil
	}
	return &t
}

// Set aims the net, or puts it down (nil).
func (c *captureTargetStore) Set(t *CaptureTarget) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t == nil {
		if err := os.Remove(c.file()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return safefile.WriteYAML(c.file(), t)
}

// GET /api/v1/capture-target → {target: {...} | null}
func (s *Server) getCaptureTarget(w http.ResponseWriter, r *http.Request) {
	s.JSONResponse(w, http.StatusOK, map[string]any{"target": captureTargets.Get()})
}

// PUT /api/v1/capture-target   body: {target: {id, kind?, constellation, label?} | null}
//
// A constellation given is expected to exist already, and is not made here.
// Aimed with none — as the board aims — what is caught waits to be joined:
// into a whole want, proposed one of its answers once read; into a thing or
// an answer, proposed that tile, in a constellation named then
// (capture_proposal.go).
func (s *Server) putCaptureTarget(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Target *CaptureTarget `json:"target"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	t := body.Target
	if t != nil {
		t.ID = strings.TrimSpace(t.ID)
		t.Constellation = strings.TrimSpace(t.Constellation)
		if t.ID == "" {
			s.JSONError(w, r, http.StatusBadRequest, "invalid capture target", "id is required")
			return
		}
		if t.Constellation != "" {
			if err := validateConstellationName(t.Constellation); err != nil {
				s.JSONError(w, r, http.StatusBadRequest, "invalid constellation name", err.Error())
				return
			}
		}
		if t.Kind != "want" {
			t.Kind = "thing"
		}
		if t.Label == "" {
			t.Label = t.ID
		}
	}
	if err := captureTargets.Set(t); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "could not save the capture target", err.Error())
		return
	}
	go broadcastSSE("capture_target_changed", t)
	s.JSONResponse(w, http.StatusOK, map[string]any{"target": t})
}
