package mywant

// Type conversion helper functions to reduce code duplication
// These functions provide safe type assertions with fallback logic

// AsInt safely converts any to int
// Handles int and float64 types, returns (value, ok)
func AsInt(value any) (int, bool) {
	if intVal, ok := value.(int); ok {
		return intVal, true
	}
	if floatVal, ok := value.(float64); ok {
		return int(floatVal), true
	}
	return 0, false
}

// AsString safely converts any to string
// Handles string type only, returns (value, ok)
func AsString(value any) (string, bool) {
	if strVal, ok := value.(string); ok {
		return strVal, true
	}
	return "", false
}

// AsMap safely converts any to map[string]any
// Returns (value, ok)
func AsMap(value any) (map[string]any, bool) {
	if mapVal, ok := value.(map[string]any); ok {
		return mapVal, true
	}
	return nil, false
}

// AsArray safely converts any to []any
// Returns (value, ok)
func AsArray(value any) ([]any, bool) {
	if arrayVal, ok := value.([]any); ok {
		return arrayVal, true
	}
	return nil, false
}
