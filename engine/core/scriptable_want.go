package mywant

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"sync"
	"time"
)

// interpolateRe matches ${varName} placeholders in lifecycle hook values.
var interpolateRe = regexp.MustCompile(`\$\{([^}]+)\}`)

// ScriptableWant is a generic Progressable that executes YAML-defined inline agents.
// It is used automatically when a WantTypeDefinition contains InlineAgents but has
// no registered Go implementation.
type ScriptableWant struct {
	Want
}

// ScriptableLocals holds no runtime locals; state is managed entirely via Want state.
type ScriptableLocals struct{}

// Initialize resets the agentRunGuard, copies parameters, then executes onInitialize.
// State reset (resetOnRestart) is handled generically by Want.prepareForRestart()
// before this method is called, so onInitialize always starts from a clean baseline.
func (s *ScriptableWant) Initialize() {
	if s.WantTypeDefinition == nil {
		return
	}

	// Reset agentRunGuard so DoAgents can run again on restart.
	s.agentRunGuard = sync.Map{}

	// Fill in declared parameter defaults for any key the deployed want didn't
	// override. Unlike recipe-based wants (which resolve defaults via
	// ParameterDefsToMap at recipe-expansion time), a directly-deployed
	// custom want type has no other point where its `parameters:` defaults
	// ever reach Spec.Params — leaving onInitialize's params mapping (and any
	// GetParameter/GetStringParam call) to see an unset value even though a
	// default was declared.
	if len(s.WantTypeDefinition.Parameters) > 0 {
		s.metadataMutex.Lock() // as GetSpec clones under it
		if s.Spec.Params == nil {
			s.Spec.Params = make(map[string]any)
		}
		for _, paramDef := range s.WantTypeDefinition.Parameters {
			if paramDef.Default == nil {
				continue
			}
			if _, exists := s.Spec.Params[paramDef.Name]; !exists {
				s.Spec.Params[paramDef.Name] = paramDef.Default
			}
		}
		s.metadataMutex.Unlock()
	}

	// Copy spec params into state using declared labels.
	// Skip when resetOnRestart is explicitly false: state was already restored
	// from the persisted snapshot and copying params would overwrite it with defaults.
	skipParamCopy := s.Spec.ResetOnRestart != nil && !*s.Spec.ResetOnRestart
	if !skipParamCopy {
		labels := make(map[string]string, len(s.WantTypeDefinition.State))
		persistent := make(map[string]bool, len(s.WantTypeDefinition.State))
		for _, sd := range s.WantTypeDefinition.State {
			labels[sd.Name] = string(sd.Label)
			persistent[sd.Name] = sd.Persistent
		}
		for k := range s.Spec.Params {
			// GetParameter, not the raw map: a param declared as
			// {fromGlobalParam: key} keeps that declaration in Spec.Params by
			// design, and its resolved value lives beside it. Copying the raw
			// map put the declaration itself into state, where everything
			// downstream — skill arguments included — read it as the value.
			v, ok := s.GetParameter(k)
			if !ok {
				continue
			}
			switch labels[k] {
			case "goal":
				s.SetGoal(k, v)
			case "plan":
				s.SetPlan(k, v)
			default:
				// A persistent current field is declared to survive a restart
				// — the same contract prepareForRestart's initialValue reset
				// already honours (it skips persistent fields outright). This
				// copy has to honour it too, or persistent:true is a lie: a
				// checklist's `items` is persistent, but its `items` param —
				// the initial seed, defaulted to [] by the fill-in above —
				// still overwrote the live list on every restart, silently
				// deleting whatever the user had checked off. A param is only
				// ever meant to seed a persistent field once, at creation; a
				// restart is not a creation.
				// It seeds a persistent field only while the want is new —
				// the field still empty and no answer ever kept (answers come
				// back before Initialize, chain_builder.go): a list emptied by
				// hand has kept that as an answer, and a restart leaves it.
				if _, isStateDefined := labels[k]; isStateDefined {
					if !persistent[k] || s.seedsPersistent(k) {
						s.SetCurrent(k, v)
					}
				}
			}
		}
	}

	// Run onInitialize (sets plan fields, copies additional params, runs agents).
	if s.WantTypeDefinition.OnInitialize != nil {
		s.execLifecycleHook(s.WantTypeDefinition.OnInitialize)
	}
}

// OnDelete executes the onDelete lifecycle hook if defined.
func (s *ScriptableWant) OnDelete() {
	if s.WantTypeDefinition == nil || s.WantTypeDefinition.OnDelete == nil {
		return
	}
	// Reset all agent run guards so DoAgents that already ran during
	// onInitialize can be re-executed by the onDelete hook.
	s.agentRunGuard = sync.Map{}
	s.execLifecycleHook(s.WantTypeDefinition.OnDelete)
}

// execLifecycleHook applies state changes declared in a lifecycle hook and
// optionally calls ExecuteAgents.
//
// String values in current/plan/goal support ${varName} interpolation.
// Variables are resolved from current state after params have been copied,
// and also directly from spec params as a fallback.
func (s *ScriptableWant) execLifecycleHook(hook *LifecycleHookDef) {
	// Apply params first so they are available for interpolation below.
	// Interpolate env vars / state refs in param values at copy time.
	for stateKey, paramKey := range hook.Params {
		if v, ok := s.GetParameter(paramKey); ok {
			s.SetCurrent(stateKey, s.interpolate(fmt.Sprintf("%v", v)))
		}
	}
	for k, v := range hook.Current {
		s.SetCurrent(k, s.interpolate(fmt.Sprintf("%v", v)))
	}
	for k, v := range hook.Plan {
		s.SetPlan(k, s.interpolate(fmt.Sprintf("%v", v)))
	}
	for k, v := range hook.Goal {
		s.SetGoal(k, s.interpolate(fmt.Sprintf("%v", v)))
	}
	if len(hook.MergeParent) > 0 {
		resolved := make(map[string]any, len(hook.MergeParent))
		for k, v := range hook.MergeParent {
			resolved[k] = s.interpolate(fmt.Sprintf("%v", v))
		}
		s.MergeParentState(resolved)
	}
	if hook.ExecuteAgents {
		if err := s.ExecuteAgents(); err != nil {
			s.StoreLog("[ScriptableWant] ExecuteAgents error in lifecycle hook: %v", err)
		}
	}
}

// interpolate replaces ${varName} placeholders with values from current state,
// falling back to spec params, then environment variables.
func (s *ScriptableWant) interpolate(tmpl string) string {
	return interpolateRe.ReplaceAllStringFunc(tmpl, func(m string) string {
		key := m[2 : len(m)-1] // strip ${ and }
		if v := GetCurrent[any](&s.Want, key, nil); v != nil {
			return toTemplateString(v)
		}
		if pv, ok := s.GetParameter(key); ok {
			return toTemplateString(pv)
		}
		if ev := os.Getenv(key); ev != "" {
			return ev
		}
		return m // keep placeholder if not resolved
	})
}

// toTemplateString converts a value to a string for template substitution.
// Maps and slices are JSON-encoded so they embed correctly in JSON templates.
func toTemplateString(v any) string {
	switch v.(type) {
	case map[string]any, []any:
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return fmt.Sprintf("%v", v)
}

// IsAchieved evaluates the declarative achieved condition.
// Priority: finalizeWhen.achieved > achievedWhen (deprecated) > implicit status!=pending > achieved field.
func (s *ScriptableWant) IsAchieved() bool {
	if s.WantTypeDefinition != nil {
		def := s.WantTypeDefinition
		if def.FinalizeWhen != nil && def.FinalizeWhen.Achieved != nil {
			c := def.FinalizeWhen.Achieved
			return evaluateCondition(GetCurrent[any](&s.Want, c.Field, nil), c.Operator, c.Value)
		}
		if def.AchievedWhen != nil {
			aw := def.AchievedWhen
			return evaluateCondition(GetCurrent[any](&s.Want, aw.Field, nil), aw.Operator, aw.Value)
		}
		if hasStatusPendingField(def) {
			// Implicit rule: achieved when status leaves "pending" AND is not "failed"
			status := GetCurrent(&s.Want, "status", "")
			return status != "pending" && status != "failed"
		}
	}
	return GetCurrent(&s.Want, "achieved", false)
}

// achieveGateField / failGateField: the fields its conditions read, for
// want_request.go (an answer to a request may come as a change of one).
func (s *ScriptableWant) achieveGateField() string {
	if def := s.WantTypeDefinition; def != nil {
		switch {
		case def.FinalizeWhen != nil && def.FinalizeWhen.Achieved != nil:
			return resolveConditionField(def.FinalizeWhen.Achieved.Field)
		case def.AchievedWhen != nil:
			return resolveConditionField(def.AchievedWhen.Field)
		case hasStatusPendingField(def):
			return "status"
		}
	}
	return "achieved"
}

func (s *ScriptableWant) failGateField() string {
	if def := s.WantTypeDefinition; def != nil && def.FinalizeWhen != nil && def.FinalizeWhen.Failed != nil {
		return resolveConditionField(def.FinalizeWhen.Failed.Field)
	}
	return ""
}

// IsFailed evaluates the declarative failed condition (finalizeWhen.failed).
// Returns false if no failed condition is defined.
func (s *ScriptableWant) IsFailed() bool {
	if s.WantTypeDefinition == nil || s.WantTypeDefinition.FinalizeWhen == nil {
		return false
	}
	c := s.WantTypeDefinition.FinalizeWhen.Failed
	if c == nil {
		return false
	}
	return evaluateCondition(GetCurrent[any](&s.Want, c.Field, nil), c.Operator, c.Value)
}

// hasStatusPendingField reports whether the want type defines a "status" state field
// whose initialValue is "pending". This is the convention used by MRS-based want types,
// allowing them to omit an explicit achievedWhen block.
func hasStatusPendingField(def *WantTypeDefinition) bool {
	for _, sd := range def.State {
		if sd.Name == "status" {
			v, _ := sd.InitialValue.(string)
			return v == "pending"
		}
	}
	return false
}

// Progress calls ExecuteAgents for any do-type inline agents.
// When the want is already achieved, executes the onAchieved lifecycle hook instead.
// Think and Monitor agents are started automatically by StartBackgroundAgents().
func (s *ScriptableWant) Progress() {
	// Achieved for the request it is on (want_request.go): an answer kept
	// from the request before is no reason not to run.
	if s.AchievedNow(s.IsAchieved()) {
		if s.WantTypeDefinition != nil && s.WantTypeDefinition.OnAchieved != nil {
			s.execLifecycleHook(s.WantTypeDefinition.OnAchieved)
		}
		return
	}
	if err := s.ExecuteAgents(); err != nil {
		s.StoreLog("[ScriptableWant] ExecuteAgents error: %v", err)
	}
}

// resolveSpecialValue expands built-in special values in achievedWhen.value.
// Currently supports "$today" → current date as "YYYY-MM-DD".
func resolveSpecialValue(v any) any {
	if s, ok := v.(string); ok && s == "$today" {
		return time.Now().Format("2006-01-02")
	}
	return v
}

// resolveConditionField returns the field name to look up, defaulting to "final_result"
// when field is empty. This allows isSatisfied conditions to omit the field entirely.
func resolveConditionField(field string) string {
	if field == "" {
		return "final_result"
	}
	return field
}

// evaluateCondition compares actual (from state) against expected using the operator.
// When operator is empty the condition is treated as "field == true",
// allowing boolean fields to be used without explicit operator/value.
func evaluateCondition(actual any, operator string, expected any) bool {
	if operator == "" {
		// Default: treat as boolean truthy check (field == true)
		switch v := actual.(type) {
		case bool:
			return v
		case nil:
			return false
		default:
			return fmt.Sprintf("%v", actual) == "true"
		}
	}
	expected = resolveSpecialValue(expected)
	// Convert to float64 for numeric comparisons.
	af, aOK := toFloat64(actual)
	ef, eOK := toFloat64(expected)
	if aOK && eOK {
		switch operator {
		case "==":
			return af == ef
		case "!=":
			return af != ef
		case ">":
			return af > ef
		case ">=":
			return af >= ef
		case "<":
			return af < ef
		case "<=":
			return af <= ef
		}
	}
	// Fall back to string/equality comparison.
	// Treat nil as empty string so that an unset state field (nil) compares equal
	// to "" rather than "<nil>". This prevents false-positive IsFailed() when a
	// "failed" condition checks `error != ""` and the error field was never written.
	anyToStr := func(v any) string {
		if v == nil {
			return ""
		}
		return fmt.Sprintf("%v", v)
	}
	switch operator {
	case "==":
		return anyToStr(actual) == anyToStr(expected)
	case "!=":
		return anyToStr(actual) != anyToStr(expected)
	}
	return false
}

func toFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case float32:
		return float64(x), true
	}
	return 0, false
}

// createScriptableFactory returns a WantFactory for a YAML-only want type.
func createScriptableFactory(def *WantTypeDefinition) WantFactory {
	return func(metadata Metadata, spec WantSpec) Progressable {
		locals := &ScriptableLocals{}
		baseWant := NewWantWithLocals(metadata, spec, locals, def.Metadata.Name)
		sw := &ScriptableWant{}
		sw.Want.Metadata = baseWant.Metadata
		sw.Want.Spec = baseWant.Spec
		sw.Want.WantType = baseWant.WantType
		sw.Want.Locals = baseWant.Locals
		sw.Want.Init()
		return sw
	}
}

// registerInlineAgents registers Go agent functions for each InlineAgentDef in the definition
// into both agentFactoryRegistry (for deferred registration) and, if registry != nil,
// directly into the live AgentRegistry.
//
// Passing a non-nil registry is required when this is called AFTER
// RegisterAllKnownAgentImplementations() has already run (e.g., on server startup where
// StoreWantTypeDefinition is called after the agent registry has been fully populated).
//
// It also appends generated capability names to def.Requires so that
// StartBackgroundAgents() and ExecuteAgents() can resolve them automatically.
// resolveScript returns the script content for an InlineAgentDef.
// If ScriptFile is set, the file is read from disk; otherwise Script is returned directly.
func resolveScript(ia InlineAgentDef) (string, error) {
	if ia.ScriptFile != "" {
		b, err := os.ReadFile(ia.ScriptFile)
		if err != nil {
			return "", fmt.Errorf("scriptFile %q: %w", ia.ScriptFile, err)
		}
		return string(b), nil
	}
	return ia.Script, nil
}

func registerInlineAgents(def *WantTypeDefinition, registry *AgentRegistry) {
	for _, ia := range def.InlineAgents {
		// Capability name is scoped to the want type to avoid collisions.
		capName := def.Metadata.Name + "__" + ia.Name
		runtime := resolveRuntime(ia.Runtime)

		script, err := resolveScript(ia)
		if err != nil {
			log.Printf("[WARN] registerInlineAgents: %v", err)
			continue
		}

		// Capture loop variables for use in closures.
		agentScript := script
		agentRuntime := runtime
		capabilityName := capName

		interval := defaultInterval(ia.Type, ia.Interval)
		caps := []Capability{{Name: capabilityName, Gives: []string{capabilityName}}}

		switch ia.Type {
		case "think":
			thinkFn := func(_ context.Context, want *Want) error {
				return agentRuntime.ExecuteThink(want, agentScript)
			}
			RegisterThinkAgentType(ia.Name, caps, thinkFn)
			if registry != nil {
				registerThinkAgentDirect(registry, ia.Name, caps, thinkFn)
			}
			// Record custom interval.
			if interval != 2*time.Second {
				def.MonitorCapabilities = append(def.MonitorCapabilities, MonitorCapabilityDef{
					Capability:      capabilityName,
					IntervalSeconds: int(interval.Seconds()),
				})
			}

		case "do":
			doFn := func(_ context.Context, want *Want) error {
				return agentRuntime.ExecuteDo(want, agentScript)
			}
			RegisterDoAgentType(ia.Name, caps, doFn)
			if registry != nil {
				registerDoAgentDirect(registry, ia.Name, caps, doFn)
			}

		case "monitor":
			monFn := func(_ context.Context, want *Want) (bool, error) {
				return agentRuntime.ExecuteMonitor(want, agentScript)
			}
			RegisterMonitorAgentType(ia.Name, caps, monFn)
			if registry != nil {
				registerMonitorAgentDirect(registry, ia.Name, caps, monFn)
			}
		}

		// Add to Requires so the standard agent resolution picks it up.
		def.Requires = append(def.Requires, capabilityName)
	}
}

// registerThinkAgentDirect creates and registers a ThinkAgent directly into the registry.
func registerThinkAgentDirect(registry *AgentRegistry, name string, caps []Capability, think ThinkFunc) {
	capNames := make([]string, len(caps))
	for i, c := range caps {
		capNames[i] = c.Name
		registry.RegisterCapability(c)
	}
	agent := &ThinkAgent{
		BaseAgent: *NewBaseAgent(name, capNames, ThinkAgentType),
		Think:     think,
	}
	registry.RegisterAgent(agent)
}

// registerDoAgentDirect creates and registers a DoAgent directly into the registry.
func registerDoAgentDirect(registry *AgentRegistry, name string, caps []Capability, action func(context.Context, *Want) error) {
	capNames := make([]string, len(caps))
	for i, c := range caps {
		capNames[i] = c.Name
		registry.RegisterCapability(c)
	}
	agent := &DoAgent{
		BaseAgent: *NewBaseAgent(name, capNames, DoAgentType),
		Action:    action,
	}
	registry.RegisterAgent(agent)
}

// registerMonitorAgentDirect creates and registers a MonitorAgent directly into the registry.
func registerMonitorAgentDirect(registry *AgentRegistry, name string, caps []Capability, monitor func(context.Context, *Want) (bool, error)) {
	capNames := make([]string, len(caps))
	for i, c := range caps {
		capNames[i] = c.Name
		registry.RegisterCapability(c)
	}
	agent := &MonitorAgent{
		BaseAgent: *NewBaseAgent(name, capNames, MonitorAgentType),
		Monitor:   monitor,
	}
	registry.RegisterAgent(agent)
}

// defaultInterval returns the execution interval for an inline agent.
// Falls back to the standard defaults when interval == 0.
func defaultInterval(agentType string, intervalSec int) time.Duration {
	if intervalSec > 0 {
		return time.Duration(intervalSec) * time.Second
	}
	switch agentType {
	case "monitor":
		return 5 * time.Second
	default: // "think"
		return 2 * time.Second
	}
}

// seedsPersistent says whether a persistent field is still to be seeded from
// its param: the want is new (no answer kept) and the field holds nothing.
func (s *ScriptableWant) seedsPersistent(k string) bool {
	if len(s.ResultHistoryEntries()) > 0 {
		return false
	}
	v, ok := s.getState(k)
	return !ok || isEmptyAnswer(v)
}
