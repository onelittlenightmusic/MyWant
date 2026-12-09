package client

import (
	"encoding/json"

	"time"

	ws "github.com/onelittlenightmusic/want-spec"
)

// WantExecution represents a want execution returned by the API
type WantExecution struct {
	ID      string         `json:"id"`
	Config  Config         `json:"config"`
	Status  string         `json:"status"`
	Results map[string]any `json:"results,omitempty"`
}

// Config represents the want configuration
type Config struct {
	Wants []*Want `json:"wants"`
}

// WantPhase is where a want is in its life ("reaching"), read from its
// status as the engine writes it — an object, {phase, …} (want-spec's
// WantStatus) — or as it once did, the phase alone.
type WantPhase string

// UnmarshalJSON reads either form.
func (p *WantPhase) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*p = WantPhase(s)
		return nil
	}
	var doc struct {
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return err
	}
	*p = WantPhase(doc.Phase)
	return nil
}

// UnmarshalJSON reads a want as the engine writes it — want-spec's document,
// everything the engine says of it in status ({phase, state, stateLabels,
// finalResult, hiddenState, connectivity, …}) — into the fields here: State as
// it once was ({final_result, current, goal, plan, internal}). A want written
// the old way is read as it is.
func (w *Want) UnmarshalJSON(b []byte) error {
	type plain Want
	var doc struct {
		plain
		Status json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return err
	}
	*w = Want(doc.plain)
	var st struct {
		Phase        string                `json:"phase"`
		State        map[string]any        `json:"state"`
		StateLabels  map[string]string     `json:"stateLabels"`
		FinalResult  any                   `json:"finalResult"`
		HiddenState  map[string]any        `json:"hiddenState"`
		Connectivity *ConnectivityMetadata `json:"connectivity"`
	}
	if len(doc.Status) == 0 || json.Unmarshal(doc.Status, &st) != nil {
		// Its phase alone, a string (as the engine once wrote it).
		return json.Unmarshal(doc.Status, &w.Status)
	}
	w.Status = WantPhase(st.Phase)
	if st.State != nil || st.FinalResult != nil {
		state := map[string]any{}
		for k, v := range st.State {
			label := st.StateLabels[k]
			if label == "" {
				label = "current"
			}
			bucket, _ := state[label].(map[string]any)
			if bucket == nil {
				bucket = map[string]any{}
				state[label] = bucket
			}
			bucket[k] = v
		}
		if st.FinalResult != nil {
			state["final_result"] = st.FinalResult
		}
		w.State = state
	}
	if st.HiddenState != nil {
		w.HiddenState = st.HiddenState
	}
	if st.Connectivity != nil {
		w.ConnectivityMetadata = st.Connectivity
	}
	return nil
}

// Want represents a single want definition
type Want struct {
	Metadata             Metadata              `json:"metadata"`
	Spec                 WantSpec              `json:"spec"`
	Status               WantPhase             `json:"status,omitempty"`
	State                map[string]any        `json:"state,omitempty"`
	HiddenState          map[string]any        `json:"hidden_state,omitempty"`
	ConnectivityMetadata *ConnectivityMetadata `json:"connectivity_metadata,omitempty"`
}

// ConnectivityMetadata defines want connectivity requirements and constraints
type ConnectivityMetadata struct {
	RequiredInputs  int    `json:"required_inputs"`
	RequiredOutputs int    `json:"required_outputs"`
	MaxInputs       int    `json:"max_inputs"`
	MaxOutputs      int    `json:"max_outputs"`
	WantType        string `json:"want_type"`
	Description     string `json:"description"`
}

// Metadata represents want metadata
type Metadata struct {
	ID     string            `json:"id,omitempty"`
	Name   string            `json:"name"`
	Type   string            `json:"type"`
	Labels map[string]string `json:"labels,omitempty"`
	// Annotations: what is said of it that chooses nothing — where it
	// stands on the board (mywant.io/canvas-x, -y, …), when it was made.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// ExposeEntry represents a single expose declaration in WantSpec
type ExposeEntry struct {
	CurrentState string `json:"currentState,omitempty" yaml:"currentState,omitempty"`
	Param        string `json:"param,omitempty" yaml:"param,omitempty"`
	As           string `json:"as,omitempty" yaml:"as,omitempty"`
}

// WantSpec represents want specification
type WantSpec struct {
	Params  map[string]any  `json:"params"`
	Using   []ws.UsingEntry `json:"using,omitempty"`
	When    []WhenSpec      `json:"when,omitempty"`
	Exposes []ExposeEntry   `json:"exposes,omitempty" yaml:"exposes,omitempty"`
	Imports map[string]any  `json:"imports,omitempty" yaml:"imports,omitempty"`
	Alerts  []ws.AlertRule  `json:"alerts,omitempty" yaml:"alerts,omitempty"`
	// When it speaks up (spec.voice), and whose murmurs it hears (spec.hear):
	// carried as written, or a want made from a file lost them.
	Voice *ws.VoiceSpec `json:"voice,omitempty" yaml:"voice,omitempty"`
	Hear  []ws.HearSpec `json:"hear,omitempty" yaml:"hear,omitempty"`
}

// WhenSpec defines a scheduled execution time for a Want
type WhenSpec struct {
	At              string `json:"at,omitempty" yaml:"at,omitempty"`
	Every           string `json:"every,omitempty" yaml:"every,omitempty"`
	FromGlobalParam string `json:"fromGlobalParam,omitempty" yaml:"fromGlobalParam,omitempty"`
}

// CreateWantResponse represents the response from creating a want
type CreateWantResponse struct {
	ID      string   `json:"id"`
	Status  string   `json:"status"`
	Wants   int      `json:"wants"`
	WantIDs []string `json:"want_ids"`
	Message string   `json:"message"`
}

type ImportWantsResponse struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Wants   int    `json:"wants"`
	Message string `json:"message"`
}

// ValidationResult represents validation response
type ValidationResult struct {
	Valid       bool                `json:"valid"`
	FatalErrors []ValidationError   `json:"fatalErrors"`
	Warnings    []ValidationWarning `json:"warnings"`
	WantCount   int                 `json:"wantCount"`
	ValidatedAt string              `json:"validatedAt"`
}

type ValidationError struct {
	WantName  string `json:"wantName,omitempty"`
	ErrorType string `json:"errorType"`
	Field     string `json:"field,omitempty"`
	Message   string `json:"message"`
	Details   string `json:"details,omitempty"`
}

type ValidationWarning struct {
	WantName    string `json:"wantName"`
	WarningType string `json:"warningType"`
	Field       string `json:"field,omitempty"`
	Message     string `json:"message"`
	Suggestion  string `json:"suggestion,omitempty"`
}

// APIDumpResponse represents the response from list wants (dump format)
type APIDumpResponse struct {
	Timestamp   time.Time `json:"timestamp"`
	ExecutionID string    `json:"execution_id"`
	Wants       []*Want   `json:"wants"`
}

// GenericRecipe represents a recipe structure
type GenericRecipe struct {
	Recipe RecipeContent `json:"recipe"`
}

type RecipeParameterValidation struct {
	Min  *float64 `json:"min,omitempty"`
	Max  *float64 `json:"max,omitempty"`
	Enum []any    `json:"enum,omitempty"`
}

type RecipeContent struct {
	Metadata RecipeMetadata `json:"metadata" yaml:"metadata"`
	// Parameters accepts both list format ([]ParameterDef) and legacy map format (map[string]any).
	// Use []any so YAML lists unmarshal correctly; the server handles both formats.
	Parameters           []any                                `json:"parameters,omitempty" yaml:"parameters,omitempty"`
	ParameterValidations map[string]RecipeParameterValidation `json:"parameter_validations,omitempty" yaml:"parameter_validations,omitempty"`
	Wants                []any                                `json:"wants" yaml:"wants"` // Simplified for now
	Example              *Config                              `json:"example,omitempty" yaml:"example,omitempty"`
}

type RecipeMetadata struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	CustomType  string `json:"custom_type,omitempty"`
	Category    string `json:"category,omitempty"`
}

type StateDef struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
}

type SaveRecipeFromWantRequest struct {
	WantID   string         `json:"wantId"`
	Metadata RecipeMetadata `json:"metadata"`
	State    []StateDef     `json:"state,omitempty"`
}

type WantRecipeAnalysis struct {
	WantID            string         `json:"wantId"`
	ChildCount        int            `json:"childCount"`
	RecommendedState  []StateDef     `json:"recommendedState"`
	SuggestedMetadata RecipeMetadata `json:"suggestedMetadata"`
}

type SaveRecipeResponse struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	File    string `json:"file"`
	Wants   int    `json:"wants"`
}

type Agent struct {
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	Capabilities []string          `json:"capabilities"`
	Labels       map[string]string `json:"labels,omitempty"`
}

type Capability struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

type WantType struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Version  string `json:"version"`
	Pattern  string `json:"pattern"`
}

type WantTypeListResponse struct {
	Count     int        `json:"count"`
	WantTypes []WantType `json:"wantTypes"`
}

type APILogEntry struct {
	Timestamp  string `json:"timestamp"`
	Method     string `json:"method"`
	Endpoint   string `json:"endpoint"`
	Resource   string `json:"resource"`
	Status     string `json:"status"`
	StatusCode int    `json:"statusCode"`
	Details    string `json:"details"`
}

type APILogsResponse struct {
	Count     int           `json:"count"`
	Logs      []APILogEntry `json:"logs"`
	Timestamp string        `json:"timestamp"`
}

// InteractCreateResponse represents the response from creating a new session
type InteractCreateResponse struct {
	SessionID string    `json:"session_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// InteractMessageRequest represents a message sent to an interaction session
type InteractMessageRequest struct {
	Message string           `json:"message"`
	Context *InteractContext `json:"context,omitempty"`
}

// InteractContext provides optional context for message processing
type InteractContext struct {
	PreferRecipes bool     `json:"preferRecipes"`
	Categories    []string `json:"categories,omitempty"`
}

// InteractMessageResponse represents the response with recommendations
type InteractMessageResponse struct {
	Recommendations     []Recommendation      `json:"recommendations"`
	ConversationHistory []ConversationMessage `json:"conversation_history"`
	Timestamp           time.Time             `json:"timestamp"`
}

// ConversationMessage represents a single message in the conversation
type ConversationMessage struct {
	Role      string    `json:"role"` // "user" | "assistant"
	Content   string    `json:"content"`
	Timestamp time.Time `json:"timestamp"`
}

// Recommendation represents a recommended want configuration
type Recommendation struct {
	ID          string             `json:"id"` // rec-1, rec-2, rec-3
	Title       string             `json:"title"`
	Approach    string             `json:"approach"` // "recipe" | "custom" | "hybrid"
	Description string             `json:"description"`
	Config      Config             `json:"config"`
	Metadata    RecommendationMeta `json:"metadata"`
}

// RecommendationMeta contains metadata about a recommendation
type RecommendationMeta struct {
	WantCount     int      `json:"want_count"`
	RecipesUsed   []string `json:"recipes_used,omitempty"`
	WantTypesUsed []string `json:"want_types_used"`
	Complexity    string   `json:"complexity"` // "low" | "medium" | "high"
	ProsCons      ProsCons `json:"pros_cons"`
}

// ProsCons lists pros and cons of a recommendation
type ProsCons struct {
	Pros []string `json:"pros"`
	Cons []string `json:"cons"`
}

// InteractDeployRequest represents a request to deploy a recommendation
type InteractDeployRequest struct {
	RecommendationID string               `json:"recommendation_id"`
	Modifications    *ConfigModifications `json:"modifications,omitempty"`
}

// ConfigModifications allows modifying a recommendation before deployment
type ConfigModifications struct {
	ParameterOverrides map[string]any `json:"parameterOverrides,omitempty"`
	DisableWants       []string       `json:"disableWants,omitempty"`
}

// InteractDeployResponse represents the response from deploying a recommendation
type InteractDeployResponse struct {
	ExecutionID string    `json:"execution_id"`
	WantIDs     []string  `json:"want_ids"`
	Status      string    `json:"status"`
	Message     string    `json:"message"`
	Timestamp   time.Time `json:"timestamp"`
}
