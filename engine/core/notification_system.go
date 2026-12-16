package mywant

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"time"
)

// paramExposeHandler handles ParameterChangeEvent from upper scope (global or parent want)
// and propagates the value to the local param via UpdateParameter.
// Used for exposes entries with Param field (top-down propagation).
type paramExposeHandler struct {
	want         *Want
	sourceFilter string // "__global__" for top-level, parent name for child wants
	upperKey     string // param name in the upper scope (ExposeEntry.As)
	localKey     string // local param key in this want (ExposeEntry.Param)
}

func (h *paramExposeHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:param-expose:%s→%s", h.want.Metadata.Name, h.upperKey, h.localKey)
}

func (h *paramExposeHandler) Topic() (string, string)   { return h.sourceFilter, h.upperKey }
func (h *paramExposeHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *paramExposeHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	pce, ok := event.(*ParameterChangeEvent)
	if !ok {
		return EventResponse{}
	}
	if pce.GetSourceName() != h.sourceFilter || pce.ParamName != h.upperKey {
		return EventResponse{}
	}
	h.want.UpdateParameter(h.localKey, pce.ParamValue)
	return EventResponse{Handled: true}
}

// globalStateExposeHandler handles StateChangeEvent emitted by a top-level want and
// propagates the value directly to global state as a flat key.
// Used for exposes entries with CurrentState field on top-level (no parent) wants.
type globalStateExposeHandler struct {
	want      *Want
	localKey  string // state key in this want (ExposeEntry.CurrentState)
	globalKey string // key to store in global state (ExposeEntry.As)
}

func (h *globalStateExposeHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:global-state-expose:%s→%s", h.want.Metadata.Name, h.localKey, h.globalKey)
}

func (h *globalStateExposeHandler) Topic() (string, string)   { return h.want.Metadata.Name, h.localKey }
func (h *globalStateExposeHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *globalStateExposeHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	sce, ok := event.(*StateChangeEvent)
	if !ok {
		return EventResponse{}
	}
	if sce.GetSourceName() != h.want.Metadata.Name || sce.StateKey != h.localKey {
		return EventResponse{}
	}
	StoreGlobalState(h.globalKey, sce.StateValue)
	return EventResponse{Handled: true}
}

// parentStateHandler restarts a child when a key it imports from its parent
// changes (a child reads its parent's state where it is: getState).
type parentStateHandler struct {
	child  *Want
	parent string
	key    string // the parent's state key imported
}

func (h *parentStateHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:parent-import:%s.%s", h.child.Metadata.Name, h.parent, h.key)
}
func (h *parentStateHandler) Topic() (string, string)   { return h.parent, h.key }
func (h *parentStateHandler) SubscriptionOwner() string { return h.child.Metadata.Name }

func (h *parentStateHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	if _, ok := event.(*StateChangeEvent); !ok {
		return EventResponse{}
	}
	DebugLog("[IMPORT-CHANGE] %s: key %q changed on parent %s, restarting\n", h.child.Metadata.Name, h.key, h.parent)
	restartWantWithFallback(h.child)
	return EventResponse{Handled: true}
}

// parentParamHandler restarts a child when a parameter of its parent it uses
// changes (shouldRestartOnParamChange says which).
type parentParamHandler struct {
	child  *Want
	parent string
}

func (h *parentParamHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:parent-param:%s", h.child.Metadata.Name, h.parent)
}
func (h *parentParamHandler) Topic() (string, string)   { return h.parent, AnyTopic }
func (h *parentParamHandler) SubscriptionOwner() string { return h.child.Metadata.Name }

func (h *parentParamHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	pce, ok := event.(*ParameterChangeEvent)
	if !ok || !shouldRestartOnParamChange(h.child, pce.ParamName) {
		return EventResponse{}
	}
	DebugLog("[PARAMETER CHANGE] %s: param %q changed to %v, restarting\n", h.child.Metadata.Name, pce.ParamName, pce.ParamValue)
	restartWantWithFallback(h.child)
	return EventResponse{Handled: true}
}

// paramRefHandler asks for a reconcile when a global parameter one of the
// want's parameters references ({fromGlobalParam}) changes: its effective
// value has changed, which reconcile compares — that is what restarts it.
// Before, every global parameter written searched every configured want for
// a reference (hasParamRef).
type paramRefHandler struct {
	want *Want
	key  string // the global parameter referenced
}

func (h *paramRefHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:param-ref:%s", h.want.Metadata.Name, h.key)
}
func (h *paramRefHandler) Topic() (string, string)   { return globalStateSource, h.key }
func (h *paramRefHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *paramRefHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	if _, ok := event.(*ParameterChangeEvent); !ok {
		return EventResponse{}
	}
	if cb := GetGlobalChainBuilder(); cb != nil {
		_ = cb.TriggerReconcile() // full: a reconcile is pending, and will see this too
	}
	return EventResponse{Handled: true}
}

// importWakeHandler wakes a want when a global state key it imports changes:
// its monitor runs now, rather than at its next poll — a chain of wants on
// the board (mouth → esophagus → …) waited up to a poll interval at every
// link. A wake, not a restart: a want reads its imports where it is
// (getState), so its monitor running again is all it takes; one already
// pending is not asked twice (PollingAgent.Trigger). A parameter handed on
// (asGlobalParam) restarts its readers instead: a new request to them, this a
// new value to read.
type importWakeHandler struct {
	want *Want
	key  string // the global state key imported (a key of Spec.Imports)
}

func (h *importWakeHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:import-wake:%s", h.want.Metadata.Name, h.key)
}
func (h *importWakeHandler) Topic() (string, string)   { return globalStateSource, h.key }
func (h *importWakeHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *importWakeHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	if _, ok := event.(*GlobalStateChangeEvent); !ok {
		return EventResponse{}
	}
	// A want labelled to wait (mywant.io/wait) is woken that much later, by
	// the scheduler (its wake), not now.
	if d := h.want.waitBeforeWake(); d > 0 {
		h.want.wakeBy(time.Now().Add(d))
		return EventResponse{Handled: true}
	}
	h.want.TriggerMonitorAgents()
	return EventResponse{Handled: true}
}

// currentStateExposeHandler handles StateChangeEvent emitted by this want and
// propagates the value to the parent want's state as a different key.
// Used for exposes entries with CurrentState field (bottom-up propagation).
type currentStateExposeHandler struct {
	want       *Want
	localKey   string // state key in this want (ExposeEntry.CurrentState)
	parentName string // parent want name to push the state to
	parentKey  string // state key in parent (ExposeEntry.As)
}

func (h *currentStateExposeHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:state-expose:%s→%s.%s", h.want.Metadata.Name, h.localKey, h.parentName, h.parentKey)
}

func (h *currentStateExposeHandler) Topic() (string, string)   { return h.want.Metadata.Name, h.localKey }
func (h *currentStateExposeHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *currentStateExposeHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	sce, ok := event.(*StateChangeEvent)
	if !ok {
		return EventResponse{}
	}
	if sce.GetSourceName() != h.want.Metadata.Name || sce.StateKey != h.localKey {
		return EventResponse{}
	}
	if h.parentKey == "final_result" {
		// final_result is already stored by EndProgressCycle; no propagation to parent/global.
		return EventResponse{Handled: true}
	}
	parent := findWantByName(h.parentName)
	if parent == nil {
		return EventResponse{}
	}
	parent.StoreState(h.parentKey, sce.StateValue)
	return EventResponse{Handled: true}
}

// goalStateExposeHandler handles StateChangeEvent emitted by this want and
// propagates the value to the parent want's Goal-labeled state via SetGoal.
// Used for exposes entries with CurrentState + AsGoal fields (bottom-up to parent Goal).
type goalStateExposeHandler struct {
	want       *Want
	localKey   string // state key in this want (ExposeEntry.CurrentState)
	parentName string // parent want name
	parentKey  string // goal key in parent (ExposeEntry.AsGoal)
}

func (h *goalStateExposeHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:goal-expose:%s→%s.%s", h.want.Metadata.Name, h.localKey, h.parentName, h.parentKey)
}

func (h *goalStateExposeHandler) Topic() (string, string)   { return h.want.Metadata.Name, h.localKey }
func (h *goalStateExposeHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *goalStateExposeHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	sce, ok := event.(*StateChangeEvent)
	if !ok {
		return EventResponse{}
	}
	if sce.GetSourceName() != h.want.Metadata.Name || sce.StateKey != h.localKey {
		return EventResponse{}
	}
	parent := findWantByName(h.parentName)
	if parent == nil {
		return EventResponse{}
	}
	// Dedup: skip if parent goal already holds the same value (avoids cascade on every-tick re-emit).
	if existing, ok := parent.GetGoal(h.parentKey); ok && reflect.DeepEqual(existing, sce.StateValue) {
		return EventResponse{Handled: true}
	}
	parent.SetGoal(h.parentKey, sce.StateValue)
	return EventResponse{Handled: true}
}

// planStateExposeHandler handles StateChangeEvent emitted by this want and
// propagates the value to the parent want's Plan-labeled state via SetPlan.
// Used for exposes entries with CurrentState + AsPlan fields (bottom-up to parent Plan).
type planStateExposeHandler struct {
	want       *Want
	localKey   string // state key in this want (ExposeEntry.CurrentState)
	parentName string // parent want name
	parentKey  string // plan key in parent (ExposeEntry.AsPlan)
}

func (h *planStateExposeHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:plan-expose:%s→%s.%s", h.want.Metadata.Name, h.localKey, h.parentName, h.parentKey)
}

func (h *planStateExposeHandler) Topic() (string, string)   { return h.want.Metadata.Name, h.localKey }
func (h *planStateExposeHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *planStateExposeHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	sce, ok := event.(*StateChangeEvent)
	if !ok {
		return EventResponse{}
	}
	if sce.GetSourceName() != h.want.Metadata.Name || sce.StateKey != h.localKey {
		return EventResponse{}
	}
	parent := findWantByName(h.parentName)
	if parent == nil {
		return EventResponse{}
	}
	// Dedup: skip if parent already holds the same value.
	if existing, ok := parent.GetPlan(h.parentKey); ok && reflect.DeepEqual(existing, sce.StateValue) {
		return EventResponse{Handled: true}
	}
	// Use StoreState (not SetPlan) to avoid governance violations on parent want types
	// that don't declare this key as plan — the asPlan semantics are captured at the
	// expose-declaration level; storage is a plain state write.
	parent.StoreState(h.parentKey, sce.StateValue)
	return EventResponse{Handled: true}
}

// globalParamExposeHandler handles StateChangeEvent and writes the value directly
// to a named global parameter via SetGlobalParameter.
// Used for exposes entries with CurrentState + AsGlobalParam fields.
type globalParamExposeHandler struct {
	want     *Want
	localKey string // state key in this want (ExposeEntry.CurrentState)
	paramKey string // global parameter name (ExposeEntry.AsGlobalParam)
}

func (h *globalParamExposeHandler) GetSubscriberName() string {
	return fmt.Sprintf("%s:global-param-expose:%s→%s", h.want.Metadata.Name, h.localKey, h.paramKey)
}

func (h *globalParamExposeHandler) Topic() (string, string)   { return h.want.Metadata.Name, h.localKey }
func (h *globalParamExposeHandler) SubscriptionOwner() string { return h.want.Metadata.Name }

func (h *globalParamExposeHandler) OnEvent(ctx context.Context, event WantEvent) EventResponse {
	sce, ok := event.(*StateChangeEvent)
	if !ok {
		return EventResponse{}
	}
	if sce.GetSourceName() != h.want.Metadata.Name || sce.StateKey != h.localKey {
		return EventResponse{}
	}
	SetGlobalParameter(h.paramKey, sce.StateValue) //nolint:errcheck
	// Handed on: the wants reading it get a new value — shown landing on
	// them (RecordImpact), from this want, which made it.
	if !reflectDeepEqualSafe(sce.PreviousValue, sce.StateValue) {
		h.want.RecordImpact(ImpactFeed, globalParamReaders(h.paramKey), sce.StateValue)
	}
	return EventResponse{Handled: true}
}

// Global want registry for notification lookup
var (
	wantRegistry      = make(map[string]*Want)
	wantRegistryMutex sync.RWMutex

	// Notification history ring buffer (lock-free, fixed capacity)
	notificationRing = newRingBuffer[StateNotification](1000)
)

// getControllerParentName returns the parent want's name from OwnerReferences
// without calling GetParentWant (which takes reconcileMutex and can deadlock
// when called from within the reconcile loop).
func getControllerParentName(want *Want) string {
	for _, ref := range want.Metadata.OwnerReferences {
		if ref.Controller && ref.Kind == "Want" {
			return ref.Name
		}
	}
	return ""
}

// RegisterWant registers a want for notification lookup and sets up expose subscriptions.
// NOTE: This is called from addWant inside the reconcile loop while reconcileMutex
// is held. Must NOT call GetParentWant/FindWantByID (they take reconcileMutex → deadlock).
// Use getControllerParentName instead.
func RegisterWant(want *Want) {
	wantRegistryMutex.Lock()
	wantRegistry[want.Metadata.Name] = want
	wantRegistryMutex.Unlock()

	// Registered again (its spec changed, a wire was added): what it
	// subscribed to before goes first, so nothing is subscribed twice.
	want.GetSubscriptionSystem().UnsubscribeOwner(want.Metadata.Name)

	parentName := getControllerParentName(want)

	// FinalResultField needs no handler: EndProgressCycle stores final_result,
	// and the handler once registered for it only returned — called, in a
	// goroutine of its own, for every state written on the board.

	// A top-level want is woken when a global state key it imports changes
	// (a child imports its parent's state, and is restarted for it:
	// sendStateNotifications).
	// The types it hears (spec.hear): their murmurs reach it.
	subscribeHearing(want)

	// A parameter taken from a global parameter: reconciled when it changes.
	refs := map[string]bool{}
	for _, v := range want.Spec.Params {
		if key := paramRefKey(v); key != "" && !refs[key] {
			refs[key] = true
			want.GetSubscriptionSystem().Subscribe(EventTypeParameterChange, &paramRefHandler{want: want, key: key})
		}
	}

	if parentName == "" {
		for key := range want.Spec.Imports {
			want.GetSubscriptionSystem().Subscribe(EventTypeGlobalStateChange, &importWakeHandler{want: want, key: key})
		}
	} else {
		for key := range want.Spec.Imports {
			want.GetSubscriptionSystem().Subscribe(EventTypeStateChange, &parentStateHandler{child: want, parent: parentName, key: key})
		}
		want.GetSubscriptionSystem().Subscribe(EventTypeParameterChange, &parentParamHandler{child: want, parent: parentName})
	}

	// AutoExpose: register expose handlers for every exposable field in the type definition.
	// Equivalent to listing each field in spec.exposes with {currentState: X, as: X}.
	// Requires a parent (controller OwnerReference) — silently skipped for top-level wants.
	if want.Spec.AutoExpose && parentName != "" {
		cb := GetGlobalChainBuilder()
		if cb != nil {
			typeDef := cb.GetWantTypeDefinition(want.Metadata.Type)
			if typeDef != nil {
				for _, sd := range typeDef.State {
					if !sd.Exposable {
						continue
					}
					fieldName := sd.Name
					handler := &currentStateExposeHandler{
						want:       want,
						localKey:   fieldName,
						parentName: parentName,
						parentKey:  fieldName,
					}
					want.GetSubscriptionSystem().Subscribe(EventTypeStateChange, handler)
				}
			}
		}
	}

	// Subscribe handlers for each expose entry
	for _, entry := range want.Spec.Exposes {
		if entry.Param != "" {
			// Top-down: receive param from upper scope (global or parent)
			var sourceFilter string
			if parentName == "" {
				sourceFilter = "__global__"
			} else {
				sourceFilter = parentName
			}
			handler := &paramExposeHandler{
				want:         want,
				sourceFilter: sourceFilter,
				upperKey:     entry.As,
				localKey:     entry.Param,
			}
			want.GetSubscriptionSystem().Subscribe(EventTypeParameterChange, handler)
		} else if entry.CurrentState != "" {
			if entry.AsGlobalParam != "" {
				// Write local current state directly to a named global parameter.
				handler := &globalParamExposeHandler{
					want:     want,
					localKey: entry.CurrentState,
					paramKey: entry.AsGlobalParam,
				}
				want.GetSubscriptionSystem().Subscribe(EventTypeStateChange, handler)
				// Publish what the field holds right now. The handler only fires
				// on the NEXT change, so a field that already has its value —
				// which is the normal case when an expose is added to a running
				// want — would leave the global parameter missing, and anything
				// referencing it via {fromGlobalParam} unresolved.
				if v, ok := want.getState(entry.CurrentState); ok && v != nil && v != "" {
					SetGlobalParameter(entry.AsGlobalParam, v) //nolint:errcheck
				}
			} else if entry.AsGoal != "" {
				// Bottom-up: push local current state to parent's Goal-labeled state via SetGoal.
				// Top-level wants have no parent and are not supported for asGoal.
				if parentName == "" {
					WarnLog("[EXPOSE] asGoal on top-level want %q (key=%q) is not supported — no parent", want.Metadata.Name, entry.AsGoal)
					continue
				}
				handler := &goalStateExposeHandler{
					want:       want,
					localKey:   entry.CurrentState,
					parentName: parentName,
					parentKey:  entry.AsGoal,
				}
				want.GetSubscriptionSystem().Subscribe(EventTypeStateChange, handler)
			} else if entry.AsPlan != "" {
				// Bottom-up: push local current state to parent's Plan-labeled state via SetPlan.
				// Top-level wants have no parent and are not supported for asPlan.
				if parentName == "" {
					WarnLog("[EXPOSE] asPlan on top-level want %q (key=%q) is not supported — no parent", want.Metadata.Name, entry.AsPlan)
					continue
				}
				handler := &planStateExposeHandler{
					want:       want,
					localKey:   entry.CurrentState,
					parentName: parentName,
					parentKey:  entry.AsPlan,
				}
				want.GetSubscriptionSystem().Subscribe(EventTypeStateChange, handler)
			} else {
				// Bottom-up: push state to parent when local state changes.
				// "final_result" is handled specially via MergeParentState, so it works for top-level wants too.
				if parentName == "" && entry.As != "final_result" {
					// Top-level want: expose directly to global state as a flat key.
					handler := &globalStateExposeHandler{
						want:      want,
						localKey:  entry.CurrentState,
						globalKey: entry.As,
					}
					want.GetSubscriptionSystem().Subscribe(EventTypeStateChange, handler)
					continue
				}
				handler := &currentStateExposeHandler{
					want:       want,
					localKey:   entry.CurrentState,
					parentName: parentName,
					parentKey:  entry.As,
				}
				want.GetSubscriptionSystem().Subscribe(EventTypeStateChange, handler)
			}
		}
	}
}

// UnregisterWant removes a want from the registry and cleans up expose subscriptions.
func UnregisterWant(wantName string) {
	wantRegistryMutex.Lock()
	want := wantRegistry[wantName]
	delete(wantRegistry, wantName)
	wantRegistryMutex.Unlock()

	if want == nil {
		return
	}
	// Everything it subscribed to for itself: its exposes (AutoExpose and
	// asGlobalParam ones included, once left behind) and its imports.
	want.GetSubscriptionSystem().UnsubscribeOwner(wantName)
}
func findWantByName(wantName string) *Want {
	wantRegistryMutex.RLock()
	defer wantRegistryMutex.RUnlock()
	return wantRegistry[wantName]
}
func sendStateNotifications(notification StateNotification) {
	// Emit state change through unified subscription system
	emitStateChangeEvent(notification)
	// A line written for the want to say (its `say`): heard, to be made
	// ready in the other languages people read the board in (lines_said.go).
	if notification.StateKey == "say" {
		if line, ok := notification.StateValue.(string); ok {
			linesSaid([]string{line})
		}
	}
	// A child importing the key from this parent is restarted by its own
	// subscription (parentStateHandler): no search of the board for children.
	storeNotificationHistory(notification)
}

// emitStateChangeEvent emits a state change through the unified subscription system
func emitStateChangeEvent(notification StateNotification) {
	event := &StateChangeEvent{
		BaseEvent: BaseEvent{
			EventType:  EventTypeStateChange,
			SourceName: notification.SourceWantName,
			TargetName: notification.TargetWantName,
			Timestamp:  notification.Timestamp,
			Priority:   0,
		},
		StateKey:      notification.StateKey,
		StateValue:    notification.StateValue,
		PreviousValue: notification.PreviousValue,
	}
	GetGlobalSubscriptionSystem().Emit(context.Background(), event)
}
func sendParameterNotifications(notification StateNotification) {
	// Emit through unified subscription system
	emitParameterChangeEvent(notification)
	// Its children are restarted by their own subscriptions
	// (parentParamHandler), each deciding by shouldRestartOnParamChange.
	storeNotificationHistory(notification)
}

// shouldRestartOnParamChange reports whether child should be restarted when
// changedKey changes on its parent. Guards:
//   - target_param == key: child is the *source* of the change (slider etc.) — skip.
//   - exposes[Param=key]: paramExposeHandler handles the propagation — skip.
//   - key not in Spec.Params: child doesn't use this param — skip.
func shouldRestartOnParamChange(child *Want, key string) bool {
	if _, bound := child.GetParameter(key); !bound {
		DebugLog("[PARAMETER CHANGE] %s: skipping (param %q not bound)\n", child.Metadata.Name, key)
		return false
	}
	if tp, ok := child.GetParameter("target_param"); ok && tp == key {
		DebugLog("[PARAMETER CHANGE] %s: skipping (source of change via target_param=%q)\n", child.Metadata.Name, key)
		return false
	}
	for _, e := range child.Spec.Exposes {
		if e.Param != "" && e.As == key {
			DebugLog("[PARAMETER CHANGE] %s: skipping (receives %q via exposes)\n", child.Metadata.Name, key)
			return false
		}
	}
	return true
}

// restartWantWithFallback restarts a want via the global ChainBuilder, falling back
// to the want's own RestartWant if the builder is unavailable or returns an error.
func restartWantWithFallback(want *Want) {
	cb := GetGlobalChainBuilder()
	if cb != nil {
		if err := cb.RestartWant(want.Metadata.ID); err != nil {
			want.NewRequest(RequestByRestart)
			want.RestartWant()
		}
	} else {
		want.NewRequest(RequestByRestart)
		want.RestartWant()
	}
}

// emitParameterChangeEvent emits a parameter change through the unified subscription system
func emitParameterChangeEvent(notification StateNotification) {
	event := &ParameterChangeEvent{
		BaseEvent: BaseEvent{
			EventType:  EventTypeParameterChange,
			SourceName: notification.SourceWantName,
			TargetName: notification.TargetWantName,
			Timestamp:  notification.Timestamp,
			Priority:   0,
		},
		ParamName:     notification.StateKey,
		ParamValue:    notification.StateValue,
		PreviousValue: notification.PreviousValue,
	}

	GetGlobalSubscriptionSystem().Emit(context.Background(), event)
}
func storeNotificationHistory(notification StateNotification) {
	notificationRing.Append(notification)
}

func GetNotificationHistory(limit int) []StateNotification {
	return notificationRing.Snapshot(limit)
}

// ClearNotificationHistory clears the notification history.
func ClearNotificationHistory() {
	notificationRing.Clear()
}

// GetRegisteredListeners returns the list of subscriber names currently registered
// in the global unified subscription system. This is useful for debugging and
// for demo code to introspect active listeners.
func GetRegisteredListeners() []string {
	uss := GetGlobalSubscriptionSystem()
	uss.mutex.RLock()
	defer uss.mutex.RUnlock()

	seen := make(map[string]bool)
	names := make([]string, 0)
	for _, subs := range uss.subscriptions {
		for _, s := range subs {
			name := s.GetSubscriberName()
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

// GetSubscriptions returns a map of subscriber -> StateSubscriptions declared
// on each registered want. This is intended for demo and debugging purposes.
func GetSubscriptions() map[string][]StateSubscription {
	wantRegistryMutex.RLock()
	defer wantRegistryMutex.RUnlock()

	result := make(map[string][]StateSubscription)
	for _, w := range wantRegistry {
		if len(w.Spec.StateSubscriptions) > 0 {
			// copy to avoid sharing underlying slice
			subsCopy := make([]StateSubscription, len(w.Spec.StateSubscriptions))
			copy(subsCopy, w.Spec.StateSubscriptions)
			result[w.Metadata.Name] = subsCopy
		}
	}
	return result
}

// reflectDeepEqualSafe is reflect.DeepEqual, for an event's previous and new
// values (either may be nil).
func reflectDeepEqualSafe(a, b any) bool { return reflect.DeepEqual(a, b) }
