package mywant

import "strings"

// A want's annotations choose nothing (unlike labels): mywant.io/canvas* (board place),
// created-at, archived-status, art. Ones saved as labels are moved on load (MoveAnnotations).

// IsAnnotationKey says whether a key is kept as an annotation.
func IsAnnotationKey(k string) bool {
	switch k {
	case "mywant.io/created-at", "mywant.io/archived-status", "mywant.io/art":
		return true
	}
	return strings.HasPrefix(k, "mywant.io/canvas")
}

// MoveAnnotations moves the annotations a saved want's labels carry to its
// annotations.
func MoveAnnotations(m *Metadata) {
	for k, v := range m.Labels {
		if !IsAnnotationKey(k) {
			continue
		}
		if m.Annotations == nil {
			m.Annotations = map[string]string{}
		}
		m.Annotations[k] = v
		delete(m.Labels, k)
	}
}
