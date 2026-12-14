package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	want_spec "github.com/onelittlenightmusic/want-spec"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	mywant "mywant/engine/core"
	"mywant/engine/ext"
	"mywant/engine/types"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gopkg.in/yaml.v3"
)

// detectLANIP returns this machine's LAN-facing IPv4 address (the one used
// to reach the public internet), or "" if it can't be determined. Used only
// as a suggested default for web_inspector_lan_host — "localhost" (what a
// browser sees when the GUI is opened on the same machine as the mywant
// server) is meaningless to a phone on the same Wi-Fi, which needs the
// actual LAN address instead. No packets are actually sent — dialing UDP
// just asks the OS which local interface/IP it would use for that route.
func detectLANIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return ""
	}
	return addr.IP.String()
}

// Config
func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	resp := s.config
	resp.DetectedLANIP = detectLANIP()
	s.JSONResponse(w, http.StatusOK, resp)
}

// applyFrontendConfig copies the frontend-editable fields of newConfig onto
// s.config and persists them. Server-owned fields (Port, Host, Debug,
// DetectedLANIP, …) are deliberately absent: a client must not be able to
// rewrite them through the config endpoint.
func (s *Server) applyFrontendConfig(newConfig Config) {
	s.config.HeaderPosition = newConfig.HeaderPosition
	s.config.ColorMode = newConfig.ColorMode
	s.config.CardHeight = newConfig.CardHeight
	s.config.CardOpacity = newConfig.CardOpacity
	s.config.SoundEnabled = newConfig.SoundEnabled
	if newConfig.IconFont != "" {
		s.config.IconFont = newConfig.IconFont
	}
	if newConfig.SystemFontSize != "" {
		s.config.SystemFontSize = newConfig.SystemFontSize
	}
	if newConfig.GeocodeCountry != "" {
		s.config.GeocodeCountry = newConfig.GeocodeCountry
	}
	s.config.CanvasWeatherEffect = newConfig.CanvasWeatherEffect
	s.config.Ext = ext.Clone(newConfig.Ext)
	s.config.InteractionMode = newConfig.InteractionMode
	s.config.WebInspectorLANHost = newConfig.WebInspectorLANHost
	s.config.WebInspectorCACertPath = newConfig.WebInspectorCACertPath
	s.config.WebInspectorExternalHost = newConfig.WebInspectorExternalHost

	// Persist to ~/.mywant/config.yaml using the helper
	s.saveFrontendConfig()
}

// updateConfig is a full replace: every frontend-editable field is taken from
// the request body, so a field the caller omits is RESET, not preserved.
// Prefer PATCH unless you genuinely intend to overwrite the whole set.
func (s *Server) updateConfig(w http.ResponseWriter, r *http.Request) {
	var newConfig Config
	if err := DecodeRequest(r, &newConfig); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	s.applyFrontendConfig(newConfig)
	s.JSONResponse(w, http.StatusOK, s.config)
}

// extOf reads the ext object out of a marshalled config.
func extOf(configJSON []byte) map[string]any {
	var c struct {
		Ext map[string]any `json:"ext"`
	}
	_ = json.Unmarshal(configJSON, &c)
	return c.Ext
}

// patchConfig is a partial update: only the keys present in the request body
// change, everything else keeps its current value. This is what UI toggles
// should use — a PUT that forgets to echo back an unrelated field (say
// web_inspector_lan_host) silently wipes it.
//
// The merge happens on the JSON representation rather than field by field, so
// adding a field to Config makes it patchable with no change here.
func (s *Server) patchConfig(w http.ResponseWriter, r *http.Request) {
	var patch map[string]any
	if err := DecodeRequest(r, &patch); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	currentJSON, err := json.Marshal(s.config)
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Failed to read current config", err.Error())
		return
	}
	merged := make(map[string]any)
	if err := json.Unmarshal(currentJSON, &merged); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Failed to read current config", err.Error())
		return
	}
	// An explicit null/"" in the patch clears that field — only absent keys are
	// left alone.
	for k, v := range patch {
		merged[k] = v
	}
	// ext is merged, not replaced: toggling one extension's setting must not
	// drop the others'. See package ext.
	if p, ok := patch["ext"]; ok {
		merged["ext"] = ext.MergePatch(extOf(currentJSON), p)
	}

	mergedJSON, err := json.Marshal(merged)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid patch", err.Error())
		return
	}
	var newConfig Config
	if err := json.Unmarshal(mergedJSON, &newConfig); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid patch", err.Error())
		return
	}

	s.applyFrontendConfig(newConfig)
	s.JSONResponse(w, http.StatusOK, s.config)
}

// reloadConfigEnv re-reads the `environments:` block of config.yaml into this
// process, so `mywant config env set` reaches the running server instead of
// waiting for a restart. Skills are spawned with cmd.Env = os.Environ(), so the
// next skill run picks the new value up.
//
// Only names are returned. The values are API keys.
func (s *Server) reloadConfigEnv(w http.ResponseWriter, r *http.Request) {
	names, err := mywant.ApplyConfigEnvironments()
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Failed to reload environments", err.Error())
		return
	}

	s.globalBuilder.LogAPIOperation("POST", "/config/reload-env", "", "reloaded", len(names), "", "")
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"keys":    names,
		"loaded":  len(names),
		"message": fmt.Sprintf("applied %d environment variable(s)", len(names)),
	})
}

// The canvas background used to be a single picture uploaded here and served
// back to everybody. It is a character's own setting now — see
// SetCharacterCanvasBg and the dynamic_background want's character_id — so
// there is nothing server-wide left to upload, store or serve.

// System Controls
func (s *Server) stopServer(w http.ResponseWriter, r *http.Request) {
	log.Printf("[SYSTEM] Stop requested via API from %s", r.RemoteAddr)
	s.JSONResponse(w, http.StatusOK, map[string]string{"message": "Server stopping..."})

	// Use a goroutine to send the signal after the response is sent
	go func() {
		time.Sleep(1 * time.Second)
		log.Printf("[SYSTEM] Sending SIGTERM to self (PID: %d)", os.Getpid())
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
	}()
}

// getBusStats is what the want event bus has done since the server started:
// per event type, events emitted, handlers called, goroutines started, and
// subscribers now — what a state change costs (docs/want-pubsub-design.md).
func (s *Server) getBusStats(w http.ResponseWriter, r *http.Request) {
	s.JSONResponse(w, http.StatusOK, mywant.GetGlobalSubscriptionSystem().BusStats())
}

func (s *Server) restartServer(w http.ResponseWriter, r *http.Request) {
	log.Printf("[SYSTEM] Restart requested via API from %s", r.RemoteAddr)
	s.JSONResponse(w, http.StatusOK, map[string]string{"message": "Server restarting..."})

	go func() {
		// Wait a moment for the response to be sent
		time.Sleep(500 * time.Millisecond)
		log.Printf("[SYSTEM] Attempting self-restart via shell...")

		executable, err := os.Executable()
		if err != nil {
			log.Printf("[SYSTEM] Error getting executable path: %v", err)
			return
		}

		// Prepare arguments (exclude the executable itself)
		args := os.Args[1:]

		// Build the command line. We need to escape arguments properly if they contain spaces
		// but for MyWant common flags it should be simple.
		cmdParts := []string{executable}
		cmdParts = append(cmdParts, args...)

		// Join parts into a single command line
		fullCmd := strings.Join(cmdParts, " ")

		// Use a shell to wait for this process to exit, then start the new one
		// We use nohup and redirect output to the same log file if possible
		// or just let the new process handle its own logging (like -D mode does)
		restartCmd := exec.Command("sh", "-c", fmt.Sprintf("sleep 1 && %s", fullCmd))

		if err := restartCmd.Start(); err != nil {
			log.Printf("[SYSTEM] Error starting restart shell: %v", err)
			return
		}

		log.Printf("[SYSTEM] Restart shell spawned, exiting current process")
		os.Exit(0)
	}()
}

// Health Check
func (s *Server) healthCheck(w http.ResponseWriter, r *http.Request) {
	// The wants on the board, which is what anybody asking a server how it is
	// means by "wants". It used to count s.wants — the deploy executions the
	// interact flow parks there, almost always none — so a server running
	// thirty wants reported nought, and anything reading health to answer "how
	// many are running" (the on-device agent's mywant_status tool among them)
	// answered "none".
	wantsCount := 0
	if s.globalBuilder != nil {
		for _, want := range s.globalBuilder.GetAllWantStates() {
			if want == nil || want.Metadata.IsSystemWant {
				continue
			}
			wantsCount++
		}
	}

	version, commit := mywant.BuildInfo()
	health := map[string]any{
		"status":  "healthy",
		"wants":   wantsCount,
		"version": version,
		"server":  "mywant",
		// Whether this machine has an on-device model to ask (see
		// types.HasOnDeviceModel). The dashboard reads it to say whether
		// "Apple FM" is a real choice here or a fallback to Claude.
		"onDeviceModel": types.HasOnDeviceModel(),
	}
	if commit != "" {
		health["commit"] = commit
	}
	s.JSONResponse(w, http.StatusOK, health)
}

// Recipes
func (s *Server) createRecipe(w http.ResponseWriter, r *http.Request) {
	var recipe mywant.GenericRecipe
	if err := DecodeRequest(r, &recipe); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid recipe format", err.Error())
		return
	}
	// Always generate a dynamic GUID for the registry ID (non-persistent)
	recipeID := uuid.New().String()
	recipe.Recipe.Metadata.ID = recipeID

	if recipe.Recipe.Metadata.Name == "" {
		s.JSONError(w, r, http.StatusBadRequest, "Recipe name required", "")
		return
	}
	if err := s.recipeRegistry.CreateRecipe(recipeID, &recipe); err != nil {
		s.JSONError(w, r, http.StatusConflict, err.Error(), "")
		return
	}

	// Save to file for persistence and to enable use as a custom target type
	userRecipesDir := mywant.UserRecipesDir()
	os.MkdirAll(userRecipesDir, 0755)

	// Determine a meaningful filename based on custom_type or name
	fileBase := recipe.Recipe.Metadata.CustomType
	if fileBase == "" {
		fileBase = recipe.Recipe.Metadata.Name
	}
	fileBase = strings.ReplaceAll(fileBase, " ", "-")
	filename := fmt.Sprintf("%s/%s.yaml", userRecipesDir, fileBase)

	// Create a copy for saving to disk without the dynamic ID
	saveRecipe := recipe
	saveRecipe.Recipe.Metadata.ID = "" // Don't persist the dynamic GUID
	yamlData, _ := yaml.Marshal(saveRecipe)
	os.WriteFile(filename, yamlData, 0644)

	// Immediately register as custom target type if custom_type is provided
	if recipe.Recipe.Metadata.CustomType != "" {
		mywant.RegisterCustomTargetType(
			s.recipeRegistry,
			recipe.Recipe.Metadata.CustomType,
			recipe.Recipe.Metadata.Description,
			filename,
			mywant.ParameterDefsToMap(recipe.Recipe.Parameters),
		)
		log.Printf("[SERVER] 🎯 Registered custom target type '%s' from newly created recipe\n", recipe.Recipe.Metadata.CustomType)
	}

	s.globalBuilder.LogAPIOperation("POST", "/api/v1/recipes", recipeID, "success", http.StatusCreated, "", "Recipe created")
	s.JSONResponse(w, http.StatusCreated, map[string]string{"id": recipeID, "message": "Recipe created"})
}

func (s *Server) listRecipes(w http.ResponseWriter, r *http.Request) {
	all := s.recipeRegistry.ListRecipes()
	if specForm(r) {
		items := make([]mywant.RecipeContent, 0, len(all))
		for _, rec := range all {
			if rec != nil {
				items = append(items, recipeDocument(rec))
			}
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Metadata.Name < items[j].Metadata.Name })
		s.writeDocument(w, r, http.StatusOK, specList(want_spec.RecipeKind, items))
		return
	}
	// By id, as clients read it: a map, so it says nothing of itself.
	s.JSONResponse(w, http.StatusOK, all)
}

// recipeDocument is a recipe as want-spec writes it: itself, saying it is one.
func recipeDocument(rec *mywant.GenericRecipe) mywant.RecipeContent {
	doc := rec.Recipe
	doc.APIVersion, doc.Kind = want_spec.ResourceAPIVersion, want_spec.RecipeKind
	return doc
}

func (s *Server) getRecipe(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	recipe, exists := s.recipeRegistry.GetRecipe(vars["id"])
	if !exists {
		s.JSONError(w, r, http.StatusNotFound, "Recipe not found", "")
		return
	}
	if specForm(r) {
		s.writeDocument(w, r, http.StatusOK, recipeDocument(recipe))
		return
	}
	s.JSONResponse(w, http.StatusOK, typed(want_spec.RecipeKind, recipe))
}

func (s *Server) updateRecipe(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	var recipe mywant.GenericRecipe
	if err := DecodeRequest(r, &recipe); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid format", err.Error())
		return
	}
	if err := s.recipeRegistry.UpdateRecipe(vars["id"], &recipe); err != nil {
		s.JSONError(w, r, http.StatusNotFound, err.Error(), "")
		return
	}

	// Persist changes to file
	userRecipesDir := mywant.UserRecipesDir()
	os.MkdirAll(userRecipesDir, 0755)

	// Determine filename based on custom_type or name
	fileBase := recipe.Recipe.Metadata.CustomType
	if fileBase == "" {
		fileBase = recipe.Recipe.Metadata.Name
	}
	fileBase = strings.ReplaceAll(fileBase, " ", "-")
	filename := fmt.Sprintf("%s/%s.yaml", userRecipesDir, fileBase)

	// Create a copy for saving to disk without the dynamic ID
	saveRecipe := recipe
	saveRecipe.Recipe.Metadata.ID = "" // Don't persist the dynamic GUID
	yamlData, _ := yaml.Marshal(saveRecipe)
	os.WriteFile(filename, yamlData, 0644)

	// Re-register as custom target type if custom_type is provided
	if recipe.Recipe.Metadata.CustomType != "" {
		mywant.RegisterCustomTargetType(
			s.recipeRegistry,
			recipe.Recipe.Metadata.CustomType,
			recipe.Recipe.Metadata.Description,
			filename,
			mywant.ParameterDefsToMap(recipe.Recipe.Parameters),
		)
		log.Printf("[SERVER] 🎯 Updated custom target type '%s' registration\n", recipe.Recipe.Metadata.CustomType)
	}

	s.globalBuilder.LogAPIOperation("PUT", "/api/v1/recipes/"+vars["id"], vars["id"], "success", http.StatusOK, "", "Recipe updated")
	s.JSONResponse(w, http.StatusOK, map[string]string{"message": "updated"})
}

func (s *Server) deleteRecipe(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	recipeID := vars["id"]

	recipe, exists := s.recipeRegistry.GetRecipe(recipeID)
	if !exists {
		s.JSONError(w, r, http.StatusNotFound, "Recipe not found", "")
		return
	}

	if err := s.recipeRegistry.DeleteRecipe(recipeID); err != nil {
		s.JSONError(w, r, http.StatusNotFound, err.Error(), "")
		return
	}

	// Also delete the file if it's in the user recipes directory
	userRecipesDir := mywant.UserRecipesDir()

	// Determine filename based on custom_type or name as saved
	fileBase := recipe.Recipe.Metadata.CustomType
	if fileBase == "" {
		fileBase = recipe.Recipe.Metadata.Name
	}
	fileBase = strings.ReplaceAll(fileBase, " ", "-")
	filename := fmt.Sprintf("%s/%s.yaml", userRecipesDir, fileBase)

	if _, err := os.Stat(filename); err == nil {
		os.Remove(filename)
		log.Printf("[SERVER] 🗑️ Deleted recipe file: %s\n", filename)
	}

	s.globalBuilder.LogAPIOperation("DELETE", "/api/v1/recipes/"+recipeID, recipeID, "success", http.StatusNoContent, "", "Recipe deleted")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) analyzeWantForRecipe(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	wantID := vars["id"]

	// Find parent want
	var parentWant *mywant.Want
	var builder *mywant.ChainBuilder

	if s.globalBuilder != nil {
		if wnt, _, found := s.globalBuilder.FindWantByID(wantID); found {
			parentWant = wnt
			builder = s.globalBuilder
		}
	}

	if parentWant == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}

	// Collect child wants
	allWants := builder.GetAllWantStates()
	var childWants []*mywant.Want
	for _, wnt := range allWants {
		for _, ownerRef := range wnt.Metadata.OwnerReferences {
			if ownerRef.ID == wantID || (ownerRef.Name == parentWant.Metadata.Name && ownerRef.Kind == "Want") {
				childWants = append(childWants, wnt)
				break
			}
		}
	}

	// Collect recommended state fields from parentStateAccess of child capabilities
	stateMap := make(map[string]mywant.StateDef)
	collectFromCapability := func(capName string) {
		if cap, ok := s.agentRegistry.GetCapability(capName); ok {
			for _, field := range cap.ParentStateAccess {
				if _, exists := stateMap[field.Name]; !exists {
					stateMap[field.Name] = mywant.StateDef{
						Name:        field.Name,
						Description: field.Description,
						Type:        field.Type,
					}
				}
			}
		}
	}
	for _, child := range childWants {
		// Collect from all capabilities declared in spec.requires (includes ThinkAgent capabilities)
		for _, capName := range child.Spec.Requires {
			collectFromCapability(capName)
		}
	}

	// Convert map to slice
	recommendedState := make([]mywant.StateDef, 0, len(stateMap))
	for _, sd := range stateMap {
		recommendedState = append(recommendedState, sd)
	}

	analysis := WantRecipeAnalysis{
		WantID:           wantID,
		ChildCount:       len(childWants),
		RecommendedState: recommendedState,
		SuggestedMetadata: mywant.GenericRecipeMetadata{
			Name:    parentWant.Metadata.Name + "-recipe",
			Version: "1.0.0",
		},
	}

	s.JSONResponse(w, http.StatusOK, analysis)
}

func (s *Server) saveRecipeFromWant(w http.ResponseWriter, r *http.Request) {
	var req SaveRecipeFromWantRequest
	if err := DecodeRequest(r, &req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request", err.Error())
		return
	}

	// Find parent want
	var parentWant *mywant.Want
	var builder *mywant.ChainBuilder

	if s.globalBuilder != nil {
		if wnt, _, found := s.globalBuilder.FindWantByID(req.WantID); found {
			parentWant = wnt
			builder = s.globalBuilder
		}
	}

	if parentWant == nil {
		s.JSONError(w, r, http.StatusNotFound, "Want not found", "")
		return
	}

	allWants := builder.GetAllWantStates()
	var childWants []mywant.RecipeWant

	for _, wnt := range allWants {
		isChild := false
		for _, ownerRef := range wnt.Metadata.OwnerReferences {
			if ownerRef.ID == req.WantID || (ownerRef.Name == parentWant.Metadata.Name && ownerRef.Kind == "Want") {
				isChild = true
				break
			}
		}
		if isChild {
			meta := wnt.Metadata
			meta.ID = ""
			meta.Name = "" // clear runtime name; recipe loader auto-generates on deploy
			meta.OwnerReferences = nil
			childWants = append(childWants, mywant.RecipeWant{Metadata: meta, Spec: wnt.Spec})
		}
	}

	// Parameterize child want params
	generatedParams, parameterizedWants := buildParameterizedRecipe(childWants, s.wantTypeLoader)

	// Map metadata
	metaBytes, _ := json.Marshal(req.Metadata)
	var recipeMeta mywant.GenericRecipeMetadata
	json.Unmarshal(metaBytes, &recipeMeta)

	recipe := mywant.GenericRecipe{
		Recipe: mywant.RecipeContent{
			Metadata:   recipeMeta,
			Wants:      parameterizedWants,
			State:      req.State,
			Parameters: generatedParams,
		},
	}

	if recipe.Recipe.Metadata.Name == "" {
		recipe.Recipe.Metadata.Name = parentWant.Metadata.Name + "-recipe"
	}

	// Always generate a dynamic GUID for the registry ID
	recipeID := uuid.New().String()
	recipe.Recipe.Metadata.ID = recipeID

	if err := s.recipeRegistry.CreateRecipe(recipeID, &recipe); err != nil {
		s.recipeRegistry.UpdateRecipe(recipeID, &recipe)
	}

	// Save to file (~/.mywant/recipes/)
	userRecipesDir := mywant.UserRecipesDir()
	os.MkdirAll(userRecipesDir, 0755)

	fileBase := recipe.Recipe.Metadata.CustomType
	if fileBase == "" {
		fileBase = recipe.Recipe.Metadata.Name
	}
	fileBase = strings.ReplaceAll(fileBase, " ", "-")
	filename := fmt.Sprintf("%s/%s.yaml", userRecipesDir, fileBase)

	saveRecipe := recipe
	saveRecipe.Recipe.Metadata.ID = ""
	yamlData, _ := yaml.Marshal(saveRecipe)
	os.WriteFile(filename, yamlData, 0644)

	if recipe.Recipe.Metadata.CustomType != "" {
		mywant.RegisterCustomTargetType(
			s.recipeRegistry,
			recipe.Recipe.Metadata.CustomType,
			recipe.Recipe.Metadata.Description,
			filename,
			mywant.ParameterDefsToMap(recipe.Recipe.Parameters),
		)
		log.Printf("[SERVER] 🎯 Registered custom target type '%s' from newly saved recipe\n", recipe.Recipe.Metadata.CustomType)
	}

	s.globalBuilder.LogAPIOperation("POST", "/api/v1/recipes/from-want", recipeID, "success", http.StatusCreated, "", "Recipe saved")
	s.JSONResponse(w, http.StatusCreated, map[string]any{
		"id": recipeID, "message": "Recipe saved", "file": filename, "wants": len(childWants),
	})
}

// buildParameterizedRecipe converts child want params from runtime-resolved values
// back into recipe-level parameter references. Only params declared in each want
// type's definition are included; runtime-injected or undeclared keys are dropped.
//
// Naming rules for recipe-level parameter names:
//   - Key appears in exactly one child → use key as-is (e.g. "budget")
//   - Key appears in multiple children → prefix with want type (e.g. "restaurant_cost")
//   - After prefixing, still conflicts (same type twice) → append _1, _2, …
//
// Returns:
//   - parameters: map of recipe-level param name → current value (used as defaults)
//   - wants: copy of childWants with Spec.Params replaced by parameter references
func inferParamType(v any) string {
	switch v.(type) {
	case int, int64:
		return "int"
	case float64:
		return "float64"
	case bool:
		return "bool"
	default:
		return "string"
	}
}

func buildParameterizedRecipe(childWants []mywant.RecipeWant, loader *mywant.WantTypeLoader) ([]mywant.ParameterDef, []mywant.RecipeWant) {
	type entry struct {
		wantIdx  int
		wantType string
		key      string
		value    any
	}

	// Step 1: collect only declared params per child, counting cross-child key usage
	var entries []entry
	keyCount := map[string]int{}

	for i, cw := range childWants {
		var declaredKeys map[string]bool
		if loader != nil {
			if typeDef := loader.GetDefinition(cw.Metadata.Type); typeDef != nil {
				declaredKeys = make(map[string]bool, len(typeDef.Parameters))
				for _, p := range typeDef.Parameters {
					declaredKeys[p.Name] = true
				}
			}
		}
		for key, value := range cw.Spec.Params {
			if declaredKeys != nil && !declaredKeys[key] {
				continue // skip params not declared in the want type definition
			}
			entries = append(entries, entry{i, cw.Metadata.Type, key, value})
			keyCount[key]++
		}
	}

	// Step 2: determine recipe-level parameter name for each entry
	type namedEntry struct {
		entry
		paramName string
	}
	paramNameCount := map[string]int{}
	var named []namedEntry
	for _, e := range entries {
		pName := e.key
		if keyCount[e.key] > 1 {
			pName = e.wantType + "_" + e.key
		}
		named = append(named, namedEntry{e, pName})
		paramNameCount[pName]++
	}

	// Step 3: disambiguate still-conflicting names (same type appears twice)
	paramNameSeen := map[string]int{}
	var parameters []mywant.ParameterDef
	childRefs := make([]map[string]string, len(childWants))
	for i := range childWants {
		childRefs[i] = map[string]string{}
	}
	for _, ne := range named {
		pName := ne.paramName
		if paramNameCount[ne.paramName] > 1 {
			paramNameSeen[ne.paramName]++
			pName = fmt.Sprintf("%s_%d", ne.paramName, paramNameSeen[ne.paramName])
		}
		parameters = append(parameters, mywant.ParameterDef{
			Name:    pName,
			Type:    inferParamType(ne.value),
			Default: ne.value,
		})
		childRefs[ne.wantIdx][ne.key] = pName
	}

	// Step 4: rebuild child wants with parameter references instead of literal values
	result := make([]mywant.RecipeWant, len(childWants))
	for i, cw := range childWants {
		newCW := cw
		newParams := make(map[string]any, len(childRefs[i]))
		for key, ref := range childRefs[i] {
			newParams[key] = ref // string reference → substituted at deploy time
		}
		newCW.Spec.SetParamsFromMap(newParams)
		result[i] = newCW
	}

	return parameters, result
}

// Agents
func (s *Server) registerAgentYAML(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Failed to read body", err.Error())
		return
	}
	// Use a placeholder path so relative script paths resolve from custom-types dir
	yamlPath := mywant.UserCustomTypesDir() + "/agent.yaml"
	if err := s.agentRegistry.RegisterMRSAgentFromYAML(body, yamlPath); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid agent YAML", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"message": "agent registered successfully"})
}

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request) {
	var data struct {
		Name         string            `json:"name"`
		Type         string            `json:"type"`
		Capabilities []string          `json:"capabilities"`
		Labels       map[string]string `json:"labels"`
	}
	if err := DecodeDocument(r, &data, want_spec.AgentKind); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request", err.Error())
		return
	}

	base := mywant.BaseAgent{Name: data.Name, Capabilities: data.Capabilities, Type: mywant.AgentType(data.Type), Labels: data.Labels}
	var agent mywant.Agent
	if data.Type == "do" {
		agent = &mywant.DoAgent{BaseAgent: base}
	} else {
		agent = &mywant.MonitorAgent{BaseAgent: base}
	}
	s.agentRegistry.RegisterAgent(agent)
	s.JSONResponse(w, http.StatusCreated, map[string]any{"name": agent.GetName(), "type": agent.GetType(), "capabilities": agent.GetCapabilities(), "labels": agent.GetLabels()})
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	agents := s.agentRegistry.GetAllAgents()
	res := make([]map[string]any, len(agents))
	for i, a := range agents {
		res[i] = map[string]any{"name": a.GetName(), "type": a.GetType(), "capabilities": a.GetCapabilities(), "labels": a.GetLabels()}
	}
	if specForm(r) {
		s.writeDocument(w, r, http.StatusOK, specList(want_spec.AgentKind, res))
		return
	}
	s.JSONResponse(w, http.StatusOK, typedList(want_spec.AgentKind, map[string]any{"agents": res}))
}

func (s *Server) getAgent(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	if agent, ok := s.agentRegistry.GetAgent(vars["name"]); ok {
		s.writeDocument(w, r, http.StatusOK, typed(want_spec.AgentKind, map[string]any{"name": agent.GetName(), "type": agent.GetType(), "capabilities": agent.GetCapabilities(), "labels": agent.GetLabels()}))
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

func (s *Server) deleteAgent(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	if s.agentRegistry.UnregisterAgent(vars["name"]) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

// Capabilities
func (s *Server) createCapability(w http.ResponseWriter, r *http.Request) {
	var cap mywant.Capability
	if err := DecodeDocument(r, &cap, want_spec.CapabilityKind); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request", err.Error())
		return
	}
	s.agentRegistry.RegisterCapability(cap)
	s.JSONResponse(w, http.StatusCreated, cap)
}

func (s *Server) listCapabilities(w http.ResponseWriter, r *http.Request) {
	all := s.agentRegistry.GetAllCapabilities()
	if specForm(r) {
		s.writeDocument(w, r, http.StatusOK, specList(want_spec.CapabilityKind, all))
		return
	}
	s.JSONResponse(w, http.StatusOK, typedList(want_spec.CapabilityKind, map[string]any{"capabilities": all}))
}

func (s *Server) getCapability(w http.ResponseWriter, r *http.Request) {
	if cap, ok := s.agentRegistry.GetCapability(mux.Vars(r)["name"]); ok {
		s.writeDocument(w, r, http.StatusOK, typed(want_spec.CapabilityKind, cap))
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

func (s *Server) deleteCapability(w http.ResponseWriter, r *http.Request) {
	if s.agentRegistry.UnregisterCapability(mux.Vars(r)["name"]) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

func (s *Server) findAgentsByCapability(w http.ResponseWriter, r *http.Request) {
	agents := s.agentRegistry.FindAgentsByGives(mux.Vars(r)["name"])
	if agents == nil {
		agents = []mywant.Agent{}
	}
	res := make([]map[string]any, len(agents))
	for i, a := range agents {
		res[i] = map[string]any{"name": a.GetName(), "type": a.GetType(), "capabilities": a.GetCapabilities(), "labels": a.GetLabels()}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"agents": res})
}

// Want Types
func (s *Server) listWantTypes(w http.ResponseWriter, r *http.Request) {
	if s.wantTypeLoader == nil {
		s.JSONError(w, r, 503, "Loader not ready", "")
		return
	}

	defs := s.wantTypeLoader.GetAll()
	colors := wantTypeColors(defs)
	res := make([]map[string]any, len(defs))
	for i, d := range defs {
		// Distinct parameter subtypes — lets the client filter want types by the
		// subtype of a thing (thing-seeded Add Want) without fetching every full
		// definition. Everything each parameter ACCEPTS, not only what it
		// records as: a route takes a named place in a field that records
		// stations, and a list built from subType alone would have hidden it
		// from a place being dropped on the board.
		//
		// paramSlots keeps the same information un-deduplicated, one entry per
		// parameter that takes a subtype at all. A selection of several things
		// has to know whether a type has room for all of them — transit takes
		// two stations, a weather lookup takes one — and a flattened set of
		// distinct subtypes cannot answer that: it says "station" once either
		// way.
		paramSubtypes := []string{}
		paramSlots := [][]string{}
		// Which of those slots takes a LIST of values rather than one.
		//
		// A selection of several things has to know not only how many slots a
		// type has but whether one of them has no ceiling: a route takes a
		// start, an end, and any number of stops between them, and counted as
		// three slots it would refuse a fourth place. Aligned with paramSlots,
		// index for index.
		paramSlotIsList := []bool{}
		seen := map[string]bool{}
		for _, p := range d.Parameters {
			accepted := p.AcceptedSubTypes()
			if len(accepted) > 0 {
				paramSlots = append(paramSlots, accepted)
				paramSlotIsList = append(paramSlotIsList, p.Type == "array")
			}
			for _, st := range accepted {
				if !seen[st] {
					seen[st] = true
					paramSubtypes = append(paramSubtypes, st)
				}
			}
		}
		res[i] = map[string]any{
			"name":     d.Metadata.Name,
			"title":    d.Metadata.Title,
			"category": d.Metadata.Category,
			// The colour its block is filled with (want_type_color.go).
			"color":   colors[d.Metadata.Name],
			"pattern": d.Metadata.Pattern,
			// "version" is the author's hand-written metadata.version and is
			// kept for compatibility; "source" carries the version derived from
			// the artifact itself, which is the one that cannot go stale.
			"version":         d.Metadata.Version,
			"system_type":     d.Metadata.SystemType,
			"labels":          d.Metadata.Labels,
			"paramSubtypes":   paramSubtypes,
			"paramSlots":      paramSlots,
			"paramSlotIsList": paramSlotIsList,
		}
		if origin := s.wantTypeLoader.GetOrigin(d.Metadata.Name); origin != nil {
			res[i]["source"] = origin
		}
	}
	s.JSONResponse(w, http.StatusOK, typedList(want_spec.WantTypeKind, map[string]any{"wantTypes": res, "count": len(res)}))
}

// withSource returns the definition with its provenance added under "source".
// The field is injected into the definition's own JSON object rather than
// wrapping it, so clients that already read this response keep working.
func withSource(def *mywant.WantTypeDefinition, origin *mywant.WantTypeOrigin) any {
	if origin == nil {
		return def
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return def
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return def
	}
	out["source"] = origin
	return out
}

func (s *Server) getWantType(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	name := parts[len(parts)-1]
	if def := s.wantTypeLoader.GetDefinition(name); def != nil {
		if specForm(r) {
			doc := *def
			doc.APIVersion, doc.Kind = want_spec.ResourceAPIVersion, want_spec.WantTypeKind
			s.writeDocument(w, r, http.StatusOK, &doc)
			return
		}
		s.JSONResponse(w, http.StatusOK, typed(want_spec.WantTypeKind, withSource(def, s.wantTypeLoader.GetOrigin(name))))
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

func (s *Server) getRecipeExamples(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id := vars["id"]
	recipe, ok := s.recipeRegistry.GetRecipe(id)
	if !ok {
		s.JSONError(w, r, http.StatusNotFound, "Recipe not found", "")
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"id":       id,
		"name":     recipe.Recipe.Metadata.Name,
		"examples": recipe.Recipe.Examples,
	})
}

func (s *Server) getWantTypeExamples(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	name := parts[len(parts)-2]
	if def := s.wantTypeLoader.GetDefinition(name); def != nil {
		s.JSONResponse(w, http.StatusOK, map[string]any{"name": name, "examples": def.Examples})
		return
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

// Labels
func (s *Server) getLabels(w http.ResponseWriter, r *http.Request) {
	if s.globalBuilder == nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Global builder not initialized", "")
		return
	}

	// 1. Get all registered labels from the persistent registry in ChainBuilder
	keys, rawValues := s.globalBuilder.GetRegisteredLabels()

	// 2. Index owners and users in ONE pass over the wants.
	//
	// This used to walk every want once per (key, value) pair, which on a canvas
	// world meant GetAllWantStates() — a copy of the whole want map — 102 times
	// and GetLabels() — a fresh map allocation — ~20,000 times per request, all
	// to answer what a single walk answers. The label cardinality is driven by
	// canvas-x/canvas-y tile coordinates, so the old cost grew with the size of
	// the map being drawn.
	type labelKV struct{ key, value string }
	owners := map[labelKV]map[string]bool{}
	users := map[labelKV]map[string]bool{}
	add := func(index map[labelKV]map[string]bool, k, v, wantID string) {
		kv := labelKV{k, v}
		ids, ok := index[kv]
		if !ok {
			ids = map[string]bool{}
			index[kv] = ids
		}
		ids[wantID] = true
	}

	for _, want := range s.globalBuilder.GetAllWantStates() {
		wantID := want.Metadata.ID
		for k, v := range want.GetLabels() {
			add(owners, k, v, wantID)
		}
		for _, u := range want.Spec.Using {
			for k, v := range u.Labels {
				add(users, k, v, wantID)
			}
		}
	}

	sortedIDs := func(index map[labelKV]map[string]bool, kv labelKV) []string {
		out := make([]string, 0, len(index[kv]))
		for id := range index[kv] {
			out = append(out, id)
		}
		sort.Strings(out)
		return out
	}

	// 3. Prepare the response structure with owner/user info
	values := make(map[string][]map[string]any)

	for _, k := range keys {
		vStrings := rawValues[k]
		vList := make([]map[string]any, 0, len(vStrings))

		for _, v := range vStrings {
			kv := labelKV{k, v}
			vList = append(vList, map[string]any{
				"value":  v,
				"owners": sortedIDs(owners, kv),
				"users":  sortedIDs(users, kv),
			})
		}
		values[k] = vList
	}

	s.JSONResponse(w, http.StatusOK, map[string]any{
		"labelKeys":   keys,
		"labelValues": values,
	})
}

func (s *Server) addLabel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := DecodeRequest(r, &req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	if req.Key == "" || req.Value == "" {
		s.JSONError(w, r, http.StatusBadRequest, "Key and Value are required", "")
		return
	}

	if s.globalBuilder != nil {
		s.globalBuilder.AddLabelToRegistry(req.Key, req.Value)
	}

	s.JSONResponse(w, http.StatusCreated, map[string]string{
		"message": "Label registered (v2-verified)",
		"key":     req.Key,
		"value":   req.Value,
		"status":  "success",
	})
}

// Errors & Logs
func (s *Server) listErrorHistory(w http.ResponseWriter, r *http.Request) {
	sorted := make([]ErrorHistoryEntry, len(s.errorHistory))
	copy(sorted, s.errorHistory)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Timestamp > sorted[j].Timestamp })
	s.JSONResponse(w, http.StatusOK, map[string]any{"errors": sorted, "total": len(sorted)})
}

func (s *Server) getErrorHistoryEntry(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	for _, e := range s.errorHistory {
		if e.ID == id {
			s.JSONResponse(w, http.StatusOK, e)
			return
		}
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

func (s *Server) updateErrorHistoryEntry(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	for i, e := range s.errorHistory {
		if e.ID == id {
			s.errorHistory[i].Resolved = true
			s.JSONResponse(w, http.StatusOK, s.errorHistory[i])
			return
		}
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

func (s *Server) deleteErrorHistoryEntry(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["id"]
	for i, e := range s.errorHistory {
		if e.ID == id {
			s.errorHistory = append(s.errorHistory[:i], s.errorHistory[i+1:]...)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	s.JSONError(w, r, http.StatusNotFound, "Not found", "")
}

func (s *Server) getLogs(w http.ResponseWriter, r *http.Request) {
	var logs []mywant.APILogEntry
	if s.globalBuilder != nil {
		logs = s.globalBuilder.GetAPILogs()
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"logs": logs, "count": len(logs)})
}

func (s *Server) clearLogs(w http.ResponseWriter, r *http.Request) {
	if s.globalBuilder != nil {
		s.globalBuilder.ClearAPILogs()
	}
	w.WriteHeader(http.StatusOK)
}

// LLM
func (s *Server) queryLLM(w http.ResponseWriter, r *http.Request) {
	var req LLMRequest
	if err := DecodeRequest(r, &req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request", err.Error())
		return
	}

	model := req.Model
	if model == "" {
		model = "gpt-oss:20b"
	}

	resp, err := s.callOllamaLLM(model, req.Message)
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "LLM query failed", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, resp)
}

func (s *Server) callOllamaLLM(model, prompt string) (*LLMResponse, error) {
	ollamaURL := os.Getenv("GPT_BASE_URL")
	if ollamaURL == "" {
		ollamaURL = "http://localhost:11434"
	}

	reqBody, _ := json.Marshal(OllamaRequest{Model: model, Prompt: prompt})
	resp, err := http.Post(ollamaURL+"/api/generate", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var oResp OllamaResponse
	json.NewDecoder(resp.Body).Decode(&oResp)
	return &LLMResponse{Response: oResp.Response, Model: oResp.Model, Timestamp: time.Now().Format(time.RFC3339)}, nil
}

// Reactions
func (s *Server) createReactionQueue(w http.ResponseWriter, r *http.Request) {
	id, err := s.reactionQueueManager.CreateQueue()
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Failed to create reaction queue", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusCreated, map[string]string{"queue_id": id})
}

func (s *Server) listReactionQueues(w http.ResponseWriter, r *http.Request) {
	queues := s.reactionQueueManager.ListQueues()
	s.JSONResponse(w, http.StatusOK, map[string]any{"queues": queues, "count": len(queues)})
}

func (s *Server) getReactionQueue(w http.ResponseWriter, r *http.Request) {
	queue, err := s.reactionQueueManager.GetQueue(mux.Vars(r)["id"])
	if err != nil {
		s.JSONError(w, r, http.StatusNotFound, "Queue not found", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"queue_id": queue.ID, "reactions": queue.GetReactions()})
}

func (s *Server) addReactionToQueue(w http.ResponseWriter, r *http.Request) {
	var req ReactionRequest
	if err := DecodeRequest(r, &req); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request", err.Error())
		return
	}
	queueID := mux.Vars(r)["id"]
	id, err := s.reactionQueueManager.AddReactionToQueue(queueID, req.Approved, req.Comment)
	if err != nil {
		s.JSONError(w, r, http.StatusNotFound, "Queue not found", err.Error())
		return
	}
	// Immediately wake up the want that owns this queue so user_reaction_monitor
	// polls without waiting for its next ticker interval.
	if s.globalBuilder != nil {
		for _, want := range s.globalBuilder.GetAllWantStates() {
			if v, ok := want.GetCurrent("reaction_queue_id"); ok {
				if rid, _ := v.(string); rid == queueID {
					want.TriggerMonitorAgents()
					break
				}
			}
		}
	}
	s.JSONResponse(w, http.StatusOK, map[string]string{"reaction_id": id})
}

func (s *Server) deleteReactionQueue(w http.ResponseWriter, r *http.Request) {
	if err := s.reactionQueueManager.DeleteQueue(mux.Vars(r)["id"]); err != nil {
		s.JSONError(w, r, http.StatusNotFound, "Queue not found", err.Error())
		return
	}
	s.JSONResponse(w, http.StatusOK, map[string]bool{"deleted": true})
}

// Screenshots
func (s *Server) serveReplayScreenshot(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	filename := vars["filename"]
	for _, c := range filename {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			s.JSONError(w, r, http.StatusBadRequest, "invalid filename", "")
			return
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "server error", err.Error())
		return
	}
	filePath := home + "/.mywant/screenshots/" + filename
	data, err := os.ReadFile(filePath)
	if err != nil {
		s.JSONError(w, r, http.StatusNotFound, "not found", err.Error())
		return
	}
	// By extension, not always PNG: a captured page's shot is a JPEG (see
	// persistWebScreenshot), and calling it a PNG left the browser to sniff its
	// way out of the mislabel.
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg":
		w.Header().Set("Content-Type", "image/jpeg")
	case ".webp":
		w.Header().Set("Content-Type", "image/webp")
	default:
		w.Header().Set("Content-Type", "image/png")
	}
	w.Header().Set("Cache-Control", "max-age=86400")
	w.Write(data)
}

// GlobalState
func (s *Server) getGlobalState(w http.ResponseWriter, r *http.Request) {
	var stateMap map[string]any
	if s.globalBuilder != nil {
		stateMap = s.globalBuilder.GetGlobalStateAll()
	}
	if stateMap == nil {
		stateMap = make(map[string]any)
	}

	if checkETag(w, r, stateMap) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	s.JSONResponse(w, http.StatusOK, map[string]any{
		"state":     stateMap,
		"timestamp": time.Now().Format(time.RFC3339),
	})
}

func (s *Server) getGlobalParameters(w http.ResponseWriter, r *http.Request) {
	params := mywant.GetAllGlobalParameters()

	if checkETag(w, r, params) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	defs := mywant.GetAllGlobalParamDefs()
	// Merge in any definitions from want types (want type defs supplement but don't override user-defined ones)
	if s.wantTypeLoader != nil {
		defByName := make(map[string]bool, len(defs))
		for _, d := range defs {
			defByName[d.Name] = true
		}
		for _, d := range s.wantTypeLoader.GetGlobalParamDefs() {
			if !defByName[d.Name] {
				defs = append(defs, d)
			}
		}
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"parameters":  params,
		"count":       len(params),
		"types":       mywant.GetGlobalParamTypes(),
		"definitions": defs,
	})
}

func (s *Server) updateGlobalParameters(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Parameters  map[string]any        `json:"parameters"`
		Definitions []mywant.ParameterDef `json:"definitions"`
	}
	if err := DecodeRequest(r, &body); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if body.Parameters == nil {
		body.Parameters = make(map[string]any)
	}
	if err := mywant.SetAllGlobalParameters(body.Parameters); err != nil {
		s.JSONError(w, r, http.StatusInternalServerError, "Failed to save parameters", err.Error())
		return
	}
	if body.Definitions != nil {
		if err := mywant.SetGlobalParamDefs(body.Definitions); err != nil {
			s.JSONError(w, r, http.StatusInternalServerError, "Failed to save parameter definitions", err.Error())
			return
		}
	}
	// Record memo entries for global params that have a SubType defined.
	if s.thingStore != nil {
		for _, def := range body.Definitions {
			if def.SubType == "" {
				continue
			}
			if !def.ShouldRecordThing() {
				continue
			}
			val, ok := body.Parameters[def.Name]
			if !ok {
				continue
			}
			str, ok := val.(string)
			if !ok || str == "" {
				continue
			}
			if err := s.thingStore.Record(def.SubType, str); err != nil {
				mywant.WarnLog("[GlobalParams] failed to record memo %s=%q: %v", def.SubType, str, err)
			}
		}
	}
	params := mywant.GetAllGlobalParameters()
	defs := mywant.GetAllGlobalParamDefs()
	s.JSONResponse(w, http.StatusOK, map[string]any{
		"parameters":  params,
		"count":       len(params),
		"types":       mywant.GetGlobalParamTypes(),
		"definitions": defs,
	})
}

func (s *Server) deleteGlobalState(w http.ResponseWriter, r *http.Request) {
	if s.globalBuilder != nil {
		s.globalBuilder.ClearGlobalState()
		s.globalBuilder.LogAPIOperation("DELETE", "/api/v1/global-state", "", "success", http.StatusNoContent, "", "Global state cleared")
	}
	w.WriteHeader(http.StatusNoContent)
}

const guiStateWantID = "system-gui-state"

// guiStateSeq is a monotonically increasing counter incremented on every PUT to /api/v1/gui/state.
// Clients use it to detect changes without relying on the source field, enabling multi-tab sync.
var guiStateSeq int64
var guiStateSeqMu sync.Mutex

func nextGUIStateSeq() int64 {
	guiStateSeqMu.Lock()
	defer guiStateSeqMu.Unlock()
	guiStateSeq++
	return guiStateSeq
}

func currentGUIStateSeq() int64 {
	guiStateSeqMu.Lock()
	defer guiStateSeqMu.Unlock()
	return guiStateSeq
}

// guiStateResponse wraps the GUI state with a monotonic seq number for multi-tab sync.
type guiStateResponse struct {
	Seq   int64          `json:"seq"`
	State map[string]any `json:"state"`
}

// getGUIState handles GET /api/v1/gui/state
// Supports conditional GET via If-None-Match: returns 304 when seq unchanged.
func (s *Server) getGUIState(w http.ResponseWriter, r *http.Request) {
	want := s.findWantByIDInAll(guiStateWantID)
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "gui_state want not found", "")
		return
	}
	seq := currentGUIStateSeq()
	w.Header().Set("Cache-Control", "no-cache")
	if checkETagValue(w, r, fmt.Sprintf(`"%d"`, seq)) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	s.JSONResponse(w, http.StatusOK, guiStateResponse{
		Seq:   seq,
		State: s.guiStateWithConfig(want),
	})
}

// updateGUIState handles PUT /api/v1/gui/state
// Merges the request body into the gui_state want's state and increments seq.
// Supports optimistic locking via the standard If-Match header:
//   - If-Match: "<seq>" → apply only when the server's current seq matches.
//   - Mismatch → 412 Precondition Failed (client should wait for the next poll).
//   - Omitted  → unconditional write (legacy / robot CLI path).
//
// If the payload carries robot fields with a new nonce, appends a RobotLogEntry.
// guiStateExtMu serialises the read-merge-store of gui_state's `ext`.
var guiStateExtMu sync.Mutex

func (s *Server) updateGUIState(w http.ResponseWriter, r *http.Request) {
	want := s.findWantByIDInAll(guiStateWantID)
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "gui_state want not found", "")
		return
	}

	// Optimistic locking: honour If-Match when present.
	if ifMatch := strings.Trim(r.Header.Get("If-Match"), `"`); ifMatch != "" {
		currentSeq := currentGUIStateSeq()
		if ifMatch != fmt.Sprintf("%d", currentSeq) {
			w.Header().Set("ETag", fmt.Sprintf(`"%d"`, currentSeq))
			s.JSONError(w, r, http.StatusPreconditionFailed, "concurrent write conflict",
				fmt.Sprintf("client seq %s, server seq %d", ifMatch, currentSeq))
			return
		}
	}

	var updates map[string]any
	if err := DecodeRequest(r, &updates); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	// What a character opened or switched to, into their story (story.go).
	story.guiState(updates, s.storyWant)

	// Snapshot the prior values of the character-presence keys before the merge
	// so we can tell an actual ride/web-location change from a no-op rewrite
	// (the dashboard rewrites the whole gui_state block on every debounce).
	priorPresence := map[string]any{}
	for key := range updates {
		if isPresenceTraceKey(key) {
			priorPresence[key] = want.GetAllState()[key]
		}
	}

	// A character's canvas position, written here by the canvas Call action and
	// by `mywant-guiex i take`, is an instruction — and for a character that is
	// played by a want (the robot) it has to reach that want, or it reaches
	// nothing at all. See character_want_bridge.go.
	s.applyCharacterCursorToWant(updates)

	// `mywant guiex robot say` writes the words here, alongside a fresh nonce that
	// marks them as newly said rather than carried along by an unrelated update.
	// The robot speaks into the same conversation as everybody else — see
	// speech_log.go — so the record is taken on the way through.
	recordRobotSayFromGUIState(want, updates)

	// `ext` is the GUI extensions' own corner (see package ext): merged, never
	// replaced, so one window writing its character's camera does not wipe
	// another's. What is inside it is not the engine's to read.
	// Read, merge and store under one lock: two windows PUTting at once would
	// otherwise each merge onto the same old value and one write would be lost.
	if patch, ok := updates["ext"].(map[string]any); ok {
		guiStateExtMu.Lock()
		current, _ := want.GetAllState()["ext"].(map[string]any)
		want.StoreState("ext", ext.Merge(current, patch))
		if !mywant.Contains(want.ProvidedStateFields, "ext") {
			want.ProvidedStateFields = append(want.ProvidedStateFields, "ext")
		}
		guiStateExtMu.Unlock()
		delete(updates, "ext")
	}

	for key, val := range updates {
		if val == nil {
			want.DeleteState(key) // null from client means "remove this field"
		} else {
			want.StoreState(key, val)
			// gui_state keys are frequently per-character (e.g. canvas_cursor_x_<id>),
			// so the static YAML schema can't enumerate them in advance. Register
			// any new key as explicit state so GET returns it instead of dropping
			// it into hidden state (same pattern as derived_fields.go).
			if !mywant.Contains(want.ProvidedStateFields, key) {
				want.ProvidedStateFields = append(want.ProvidedStateFields, key)
			}
		}
	}

	// Archive ride / web-presence transitions as durable traces.
	logPresenceTraces(priorPresence, updates)

	// Device settings are not written here any more: they have their own
	// resource (PUT /devices/settings, handlers_devices.go) and live in
	// devices.yaml. What a client still sends under their keys is overlaid
	// with the file's on the way out (guiStateWithConfig), so it changes
	// nothing.

	// Append robot log entry when a new robot command arrives (visible=true, nonce present)
	if vis, ok := updates["robot_visible"]; ok {
		isVisible := false
		switch v := vis.(type) {
		case bool:
			isVisible = v
		case float64:
			isVisible = v != 0
		}
		nonce, _ := updates["robot_nonce"].(float64)
		if isVisible && nonce != 0 {
			entry := RobotLogEntry{
				ID:             fmt.Sprintf("rlog-%d", time.Now().UnixNano()),
				Timestamp:      time.Now().UTC().Format(time.RFC3339Nano),
				Message:        stringField(updates, "robot_message"),
				TargetType:     stringField(updates, "robot_target_type"),
				TargetID:       stringField(updates, "robot_target_id"),
				Action:         stringField(updates, "robot_action"),
				ActionPayload:  stringField(updates, "robot_action_payload"),
				NavRoute:       stringField(updates, "nav_route"),
				Nonce:          int64(nonce),
				SidebarOpen:    boolField(updates, "sidebar_open"),
				SidebarWantID:  stringField(updates, "sidebar_want_id"),
				SidebarTab:     stringField(updates, "sidebar_active_tab"),
				SettingsSubtab: stringField(updates, "sidebar_settings_subtab"),
			}
			s.robotLogMu.Lock()
			s.robotLog = append(s.robotLog, entry)
			if len(s.robotLog) > 500 {
				s.robotLog = s.robotLog[len(s.robotLog)-500:]
			}
			s.robotLogMu.Unlock()

			// Also persist to ~/.mywant/work.log.
			// A robot command with a real action or explicit target is "important"
			// (survives the 1-hour rotation); a plain say-with-no-target is not.
			action := entry.Action
			target := entry.TargetType
			isImportant := action != "" || (target != "" && target != "none")
			mywant.AppendWorkLog(mywant.WorkLogEntry{
				Ts:        entry.Timestamp,
				Type:      "robot",
				Important: isImportant,
				Data: map[string]any{
					"id":              entry.ID,
					"message":         entry.Message,
					"target_type":     entry.TargetType,
					"target_id":       entry.TargetID,
					"action":          entry.Action,
					"action_payload":  entry.ActionPayload,
					"nav_route":       entry.NavRoute,
					"nonce":           entry.Nonce,
					"sidebar_open":    entry.SidebarOpen,
					"sidebar_want_id": entry.SidebarWantID,
					"sidebar_tab":     entry.SidebarTab,
				},
			})
		}
	}

	// Log want-selection events (sidebar_want_id set by the user / robot).
	// These are always important: they record which want the user navigated to.
	if wantID, ok := updates["sidebar_want_id"]; ok {
		if id, _ := wantID.(string); id != "" {
			source := stringField(updates, "source")
			mywant.AppendWorkLog(mywant.WorkLogEntry{
				Type:      "gui_state",
				Important: true,
				Data: map[string]any{
					"event":              "want_selected",
					"sidebar_want_id":    id,
					"sidebar_active_tab": stringField(updates, "sidebar_active_tab"),
					"source":             source,
				},
			})
		}
	}

	resp := guiStateResponse{Seq: nextGUIStateSeq(), State: s.guiStateWithConfig(want)}
	go broadcastSSE("gui_state", resp)
	s.JSONResponse(w, http.StatusOK, resp)
}

// appendPendingDeviceAction handles POST /api/v1/gui/pending-action
// Appends one action to the pendingDeviceActions array in GUI state.
// Used by agents to push open-url actions to browser/device clients.
func (s *Server) appendPendingDeviceAction(w http.ResponseWriter, r *http.Request) {
	want := s.findWantByIDInAll(guiStateWantID)
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "gui_state want not found", "")
		return
	}

	var action map[string]any
	if err := DecodeRequest(r, &action); err != nil {
		s.JSONError(w, r, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}

	var actions []any
	if existing, ok := want.GetAllState()["pendingDeviceActions"]; ok {
		if arr, ok := existing.([]any); ok {
			actions = arr
		}
	}
	actions = append(actions, action)
	want.StoreState("pendingDeviceActions", actions)

	// A call invite is a deliberate social act between two players — archive it
	// so it survives work.log rotation and can inform later visitors.
	if stringField(action, "type") == "call-invite" {
		mywant.AppendWorkLog(mywant.WorkLogEntry{
			Type:      "call",
			Important: true,
			Data: map[string]any{
				"from_character_id": stringField(action, "from_character_id"),
				"to_device_id":      stringField(action, "device_id"),
				"url":               stringField(action, "url"),
				"x":                 action["x"],
				"y":                 action["y"],
			},
		})
	}

	resp := guiStateResponse{Seq: nextGUIStateSeq(), State: s.guiStateWithConfig(want)}
	go broadcastSSE("gui_state", resp)
	s.JSONResponse(w, http.StatusOK, resp)
}

// ── Character presence traces ─────────────────────────────────────────────────

// Per-character gui_state key prefixes whose transitions are worth archiving:
// who is riding whom, and which web page a character is standing on. Both are
// written as "<prefix><characterId>" (see the frontend's per-character key
// convention, e.g. canvas_cursor_x_<id>).
const (
	ridingKeyPrefix = "cursor_riding_"
	webURLKeyPrefix = "cursor_web_url_"
)

func isPresenceTraceKey(key string) bool {
	return strings.HasPrefix(key, ridingKeyPrefix) || strings.HasPrefix(key, webURLKeyPrefix)
}

// logPresenceTraces appends one durable work.log entry per ride/web-presence
// key that actually changed value. The dashboard rewrites its whole gui_state
// block on every debounce, so comparing against the pre-merge snapshot is what
// keeps this from logging a trace on every idle write.
func logPresenceTraces(prior map[string]any, updates map[string]any) {
	for key, val := range updates {
		if !isPresenceTraceKey(key) {
			continue
		}
		if fmt.Sprint(prior[key]) == fmt.Sprint(val) {
			continue
		}
		entryType, prefix := "ride", ridingKeyPrefix
		if strings.HasPrefix(key, webURLKeyPrefix) {
			entryType, prefix = "web_presence", webURLKeyPrefix
		}
		// val == nil means the key was deleted: dropped off a mount, or left
		// the web page. Recorded as an empty value so the trail shows the end.
		value := ""
		if val != nil {
			value = fmt.Sprint(val)
		}
		mywant.AppendWorkLog(mywant.WorkLogEntry{
			Type:      entryType,
			Important: true,
			Data: map[string]any{
				"character_id": strings.TrimPrefix(key, prefix),
				"value":        value,
			},
		})
	}
}

// ── Robot Log ─────────────────────────────────────────────────────────────────

// RobotLogEntry records a single robot cursor command sent from the CLI.
type RobotLogEntry struct {
	ID             string `json:"id"`
	Timestamp      string `json:"timestamp"`
	Message        string `json:"message"`
	TargetType     string `json:"target_type"`
	TargetID       string `json:"target_id"`
	Action         string `json:"action"`
	ActionPayload  string `json:"action_payload"`
	NavRoute       string `json:"nav_route"`
	Nonce          int64  `json:"nonce"`
	SidebarOpen    bool   `json:"sidebar_open"`
	SidebarWantID  string `json:"sidebar_want_id"`
	SidebarTab     string `json:"sidebar_tab"`
	SettingsSubtab string `json:"settings_subtab"`
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func boolField(m map[string]any, key string) bool {
	if v, ok := m[key]; ok {
		switch t := v.(type) {
		case bool:
			return t
		case float64:
			return t != 0
		}
	}
	return false
}

// getRobotLogs handles GET /api/v1/robot/logs
func (s *Server) getRobotLogs(w http.ResponseWriter, r *http.Request) {
	s.robotLogMu.Lock()
	logs := make([]RobotLogEntry, len(s.robotLog))
	copy(logs, s.robotLog)
	s.robotLogMu.Unlock()

	// Return newest first
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}
	s.JSONResponse(w, http.StatusOK, map[string]any{"logs": logs, "count": len(logs)})
}

// clearRobotLogs handles DELETE /api/v1/robot/logs
func (s *Server) clearRobotLogs(w http.ResponseWriter, r *http.Request) {
	s.robotLogMu.Lock()
	s.robotLog = make([]RobotLogEntry, 0)
	s.robotLogMu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// replayRobotLog handles POST /api/v1/robot/logs/{id}/replay
// Re-applies the stored robot command with a fresh nonce so the browser re-animates it.
func (s *Server) replayRobotLog(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	id := vars["id"]

	s.robotLogMu.Lock()
	var entry *RobotLogEntry
	for i := range s.robotLog {
		if s.robotLog[i].ID == id {
			cp := s.robotLog[i]
			entry = &cp
			break
		}
	}
	s.robotLogMu.Unlock()

	if entry == nil {
		s.JSONError(w, r, http.StatusNotFound, "robot log entry not found", id)
		return
	}

	want := s.findWantByIDInAll(guiStateWantID)
	if want == nil {
		s.JSONError(w, r, http.StatusNotFound, "gui_state want not found", "")
		return
	}

	// Re-apply the command with a new nonce
	newNonce := time.Now().UnixMilli()
	updates := map[string]any{
		"robot_visible":           true,
		"robot_message":           entry.Message,
		"robot_target_type":       entry.TargetType,
		"robot_target_id":         entry.TargetID,
		"robot_action":            entry.Action,
		"robot_action_payload":    entry.ActionPayload,
		"robot_nonce":             newNonce,
		"nav_route":               entry.NavRoute,
		"sidebar_open":            entry.SidebarOpen,
		"sidebar_want_id":         entry.SidebarWantID,
		"sidebar_active_tab":      entry.SidebarTab,
		"sidebar_settings_subtab": entry.SettingsSubtab,
	}
	for key, val := range updates {
		want.StoreState(key, val)
	}

	// Append the replayed command to the log too
	replayed := *entry
	replayed.ID = fmt.Sprintf("rlog-%d", time.Now().UnixNano())
	replayed.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	replayed.Nonce = newNonce
	s.robotLogMu.Lock()
	s.robotLog = append(s.robotLog, replayed)
	s.robotLogMu.Unlock()

	s.JSONResponse(w, http.StatusOK, guiStateResponse{
		Seq:   nextGUIStateSeq(),
		State: guiFields(want),
	})
}

// guiFields returns the declared GUI state fields via ProvidedStateFields.
// guiStateWithConfig returns the gui_state want's fields with the device
// settings put back from devices.yaml, which is where they actually live (see
// device_store.go).
//
// The want carries them too, as a live mirror clients read, but it is not their
// home: a world's GUI snapshot is replayed over the want's state when the world
// is entered, so anything kept only there comes undone when you switch boards.
// That is what happened to the pinned browser. Overlaying on the way out — for
// the GET response and for every SSE broadcast alike — means an unrelated PUT
// can never push a stale or empty device setting at a client either.
//
// Written unconditionally, empty included: "" is how the GUI unpins a device,
// and treating it as "no opinion" would make unpinning impossible.
func (s *Server) guiStateWithConfig(want *mywant.Want) map[string]any {
	state := guiFields(want)
	d := mywant.GetDeviceStore().Settings()
	state[mywant.DeviceKeyBrowserDevices] = d.BrowserDevices
	state[mywant.DeviceKeyHome] = mywant.GetDeviceStore().Home()
	state[mywant.DeviceKeyActiveLocation] = d.ActiveLocationDevice
	state[mywant.DeviceKeyLocationWant] = d.LocationWantID
	noticesOff := d.NoticesOff
	if noticesOff == nil {
		noticesOff = []string{}
	}
	state[mywant.DeviceKeyNoticesOff] = noticesOff
	return state
}

func guiFields(want *mywant.Want) map[string]any {
	return want.GetExplicitState()
}

// Error Logging Helper
func (s *Server) logError(r *http.Request, status int, message, errorType, details string, requestData any) {
	entry := ErrorHistoryEntry{
		ID:          fmt.Sprintf("err-%d", time.Now().UnixNano()),
		Timestamp:   time.Now().Format(time.RFC3339),
		Message:     message,
		Status:      status,
		Type:        errorType,
		Details:     details,
		Endpoint:    r.URL.Path,
		Method:      r.Method,
		RequestData: requestData,
		UserAgent:   r.Header.Get("User-Agent"),
	}
	s.errorMu.Lock()
	defer s.errorMu.Unlock()
	s.errorHistory = append(s.errorHistory, entry)
	if len(s.errorHistory) > 1000 {
		s.errorHistory = s.errorHistory[len(s.errorHistory)-1000:]
	}
}
