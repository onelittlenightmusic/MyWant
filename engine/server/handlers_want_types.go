package server

import (
	"encoding/json"
	"log"

	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"net/http"
	"regexp"

	"github.com/gorilla/mux"
	mywant "mywant/engine/core"
)

// reloadUserCustomTypesAndSync reloads user custom types in the loader and syncs
// new definitions into the global builder so deployed wants can use them immediately —
// new wants and the ones already running alike.
func (s *Server) reloadUserCustomTypesAndSync() (loaded int, warnings []string) {
	loaded, warnings = s.wantTypeLoader.ReloadUserCustomTypes()
	// The kinds of thing a custom brings come and go with it too.
	dt := reloadDataTypes()
	warnings = append(warnings, dt.warnings...)
	for _, def := range s.wantTypeLoader.GetAll() {
		s.globalBuilder.StoreWantTypeDefinition(def)
		// ...and to the wants of the type already running, or a field the new
		// version adds stays nobody's until a restart.
		s.globalBuilder.RefreshWantTypeDefinition(def)
	}
	return
}

// reloadWantTypes handles POST /api/v1/want-types/reload
// Re-scans ~/.mywant/custom-types/ and refreshes user custom type definitions without restart.
func (s *Server) reloadWantTypes(w http.ResponseWriter, _ *http.Request) {
	loaded, warnings := s.reloadUserCustomTypesAndSync()
	s.globalBuilder.LogAPIOperation("POST", "/want-types/reload", "", "reloaded", loaded, "", "")
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"loaded":   loaded,
		"warnings": warnings,
		"message":  fmt.Sprintf("reloaded %d user custom types", loaded),
	})
}

// registerWantType handles POST /api/v1/want-types
// Body: raw YAML of a wantType definition.
// The type is registered immediately (hot-reload) and persisted to yaml/want_types/custom/.
func (s *Server) registerWantType(w http.ResponseWriter, r *http.Request) {
	def, rawYAML, err := s.parseWantTypeBody(w, r)
	if err != nil {
		return // error already written
	}

	if why := s.wantTypeNotReplaced(def.Metadata.Name); why != "" {
		httpError(w, why, http.StatusConflict)
		return
	}

	if err := s.applyWantType(def, rawYAML); err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.globalBuilder.LogAPIOperation("POST", "/want-types", def.Metadata.Name, "registered", 0, "", "")
	s.JSONResponse(w, http.StatusCreated, map[string]any{
		"name":    def.Metadata.Name,
		"message": "want type registered successfully",
	})
}

// updateWantType handles PUT /api/v1/want-types/{name}
// Replaces an existing YAML-only want type definition with the new one.
func (s *Server) updateWantType(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	def, rawYAML, err := s.parseWantTypeBody(w, r)
	if err != nil {
		return
	}

	if def.Metadata.Name != name {
		httpError(w, fmt.Sprintf("URL name %q does not match YAML metadata.name %q", name, def.Metadata.Name), http.StatusBadRequest)
		return
	}

	if why := s.wantTypeNotReplaced(name); why != "" {
		httpError(w, why, http.StatusConflict)
		return
	}

	if err := s.applyWantType(def, rawYAML); err != nil {
		httpError(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.globalBuilder.LogAPIOperation("PUT", "/want-types/"+name, name, "updated", 0, "", "")
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"name":    def.Metadata.Name,
		"message": "want type updated successfully",
	})
}

// wantTypeNotReplaced says why a want type is not replaced through the API:
// made by Go code (its YAML only describes it), or a custom's — changed in
// the custom's repository, else the next custom update would undo it. It
// once asked whether the type had inline agents, which every YAML type with
// none (an API one included) failed: it could be registered, never updated.
func (s *Server) wantTypeNotReplaced(name string) string {
	if mywant.HasGoImplementation(name) {
		return fmt.Sprintf("want type %q is made by Go code and cannot be replaced through the API", name)
	}
	if o := s.wantTypeLoader.GetOrigin(name); o != nil && o.Kind == mywant.WantTypeOriginCustom {
		return fmt.Sprintf("want type %q is the custom %s's (%s): change it in that custom's repository, then mywant custom update %s", name, o.Custom, o.Version, o.Custom)
	}
	return ""
}

// deleteWantType handles DELETE /api/v1/want-types/{name}
// Removes a YAML-only want type from the live registry and deletes its persisted file.
func (s *Server) deleteWantType(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]

	if s.wantTypeLoader == nil {
		httpError(w, "want type loader not available", http.StatusServiceUnavailable)
		return
	}

	// A custom's is the custom's: taken away with it (mywant custom uninstall),
	// never by removing its directory from under it.
	if o := s.wantTypeLoader.GetOrigin(name); o != nil && o.Kind == mywant.WantTypeOriginCustom {
		httpError(w, fmt.Sprintf("want type %q is the custom %s's: mywant custom uninstall %s", name, o.Custom, o.Custom), http.StatusConflict)
		return
	}
	if err := s.wantTypeLoader.UnregisterDefinition(name); err != nil {
		status := http.StatusInternalServerError
		switch err.Error() {
		case fmt.Sprintf("want type %q not found", name):
			status = http.StatusNotFound
		case fmt.Sprintf("want type %q is a system type and cannot be deleted", name),
			fmt.Sprintf("want type %q is backed by Go code and cannot be deleted via API", name):
			status = http.StatusConflict
		}
		httpError(w, err.Error(), status)
		return
	}

	// Remove from builder registry so new wants cannot use it.
	s.globalBuilder.UnregisterWantType(name)

	// Its row, the one the API kept.
	if t, err := mywant.ResourceTable("want_types"); err == nil {
		_ = t.Delete(name)
	}

	s.globalBuilder.LogAPIOperation("DELETE", "/want-types/"+name, name, "deleted", 0, "", "")
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"name":    name,
		"message": "want type deleted successfully",
	})
}

// parseWantTypeBody reads and validates the YAML body from the request.
func (s *Server) parseWantTypeBody(w http.ResponseWriter, r *http.Request) (*mywant.WantTypeDefinition, []byte, error) {
	if s.wantTypeLoader == nil {
		httpError(w, "want type loader not available", http.StatusServiceUnavailable)
		return nil, nil, fmt.Errorf("no loader")
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1 MB limit
	if err != nil {
		httpError(w, "failed to read request body", http.StatusBadRequest)
		return nil, nil, err
	}

	def, err := s.wantTypeLoader.ParseDefinitionFromYAML(body)
	if err != nil {
		httpError(w, fmt.Sprintf("invalid want type YAML: %v", err), http.StatusBadRequest)
		return nil, nil, err
	}
	return def, body, nil
}

// applyWantType registers the definition in the loader and builder, then persists it to disk.
func (s *Server) applyWantType(def *mywant.WantTypeDefinition, rawYAML []byte) error {
	// 1. Register in loader (makes it visible to GET /want-types).
	s.wantTypeLoader.RegisterDefinition(def)

	// 2. Register factory + inline agents in the builder (hot-wire into live registry).
	s.globalBuilder.StoreWantTypeDefinition(def)

	// 3. Persist to yaml/want_types/custom/ so it survives server restart.
	if err := persistWantTypeYAML(def.Metadata.Name, rawYAML); err != nil {
		// Non-fatal: log but don't fail the registration.
		s.globalBuilder.LogAPIOperation("WARN", "/want-types", def.Metadata.Name, "persist-failed", 0, err.Error(), "")
	}

	return nil
}

// persistWantTypeYAML keeps a want type sent through the API in resources.db
// (one row a type, its document as JSON), registered again at the next start
// (loadKeptWantTypes). It was written under the server's working directory
// (engine/bundled/…, relative), which nothing read again.
func persistWantTypeYAML(name string, data []byte) error {
	if !validWantTypeName.MatchString(name) {
		return fmt.Errorf("want type name %q contains invalid characters", name)
	}
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	t, err := mywant.ResourceTable("want_types")
	if err != nil {
		return err
	}
	return t.Put(name, b)
}

// loadKeptWantTypes registers the want types kept through the API, over what
// came with the server (never over one made by Go code, or a custom's).
func loadKeptWantTypes(loader *mywant.WantTypeLoader) {
	t, err := mywant.ResourceTable("want_types")
	if err != nil {
		log.Printf("[WARN] kept want types: %v", err)
		return
	}
	_ = t.Each(func(name string, data []byte) error {
		def, err := loader.ParseDefinitionFromYAML(data)
		if err != nil {
			log.Printf("[WARN] kept want type %s: %v", name, err)
			return nil
		}
		if mywant.HasGoImplementation(name) {
			return nil
		}
		if o := loader.GetOrigin(name); o != nil && o.Kind == mywant.WantTypeOriginCustom {
			return nil
		}
		loader.RegisterDefinition(def)
		return nil
	})
}

var validWantTypeName = regexp.MustCompile(`^[a-zA-Z0-9_\-]+$`)
